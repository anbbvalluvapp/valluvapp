// Package main provides the desktop host runtime for ValluvApp.
// This file hosts private unexported methods, variables, types, and archive/network
// utilities for managing the isolated, self-contained Ollama lifecycle.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"valluvapp/shared"

	"github.com/klauspost/compress/zstd"
)

var (
	ollamaMu          sync.Mutex
	ollamaPullMu      sync.Mutex // Strictly serializes model pull operations (max 1 active pull)
	activeOllamaCmd   *exec.Cmd
	activeUpstreamURL string

	// Command-line flags backed by environment variables (auto-registered before flag.Parse() in main.go)
	flagOllamaMaxPulls        int
	flagOllamaNumParallel     int
	flagOllamaMaxLoadedModels int
	flagOllamaNoUpdate        bool
)

func registerOllamaFlags() {
	flag.IntVar(&flagOllamaMaxPulls, "ollamaMaxPulls",
		getEnvInt("VAPP_OLLAMA_MAX_PULLS", DefaultOllamaMaxPulls),
		"Max concurrent Ollama model pulls/downloads (env: VAPP_OLLAMA_MAX_PULLS, default: 1)")
	flag.IntVar(&flagOllamaNumParallel, "ollamaNumParallel",
		getEnvInt("VAPP_OLLAMA_NUM_PARALLEL", DefaultOllamaNumParallel),
		"Max parallel requests/pull workers inside Ollama (env: VAPP_OLLAMA_NUM_PARALLEL, default: 1)")
	flag.IntVar(&flagOllamaMaxLoadedModels, "ollamaMaxLoadedModels",
		getEnvInt("VAPP_OLLAMA_MAX_LOADED_MODELS", DefaultOllamaMaxLoadedModels),
		"Max models loaded in memory simultaneously (env: VAPP_OLLAMA_MAX_LOADED_MODELS, default: 1)")
	flag.BoolVar(&flagOllamaNoUpdate, "ollamaNoUpdate",
		getEnvBool("VAPP_OLLAMA_NO_UPDATE", true),
		"Disable Ollama update checks and self-update (env: VAPP_OLLAMA_NO_UPDATE, default: true)")
}

func getEnvInt(key string, fallback int) int {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

// progressTracker provides a dynamic, single-line in-place console progress bar.
type progressTracker struct {
	mu             sync.Mutex
	status         string
	digest         string
	total          int64
	completed      int64
	startTime      time.Time
	lastRender     time.Time
	lastSpeed      float64
	hasPrintedLine bool
}

func newProgressTracker() *progressTracker {
	return &progressTracker{
		startTime:  time.Now(),
		lastRender: time.Now(),
	}
}

func (pt *progressTracker) update(status, digest string, completed, total int64) {
	pt.mu.Lock()
	defer pt.mu.Unlock()

	now := time.Now()
	if digest != "" && digest != pt.digest {
		if pt.hasPrintedLine && pt.total > 0 && pt.completed >= pt.total {
			fmt.Println()
		}
		pt.digest = digest
		pt.startTime = now
		pt.lastRender = now
	}

	pt.status = status
	pt.total = total
	pt.completed = completed

	// Limit refresh frequency to ~10Hz for smooth, flicker-free rendering
	if now.Sub(pt.lastRender) < 100*time.Millisecond && completed < total {
		return
	}

	elapsed := now.Sub(pt.startTime).Seconds()
	speedMBs := 0.0
	if elapsed > 0.3 {
		speedMBs = (float64(completed) / (1024 * 1024)) / elapsed
		pt.lastSpeed = speedMBs
	} else if pt.lastSpeed > 0 {
		speedMBs = pt.lastSpeed
	}

	pt.render(speedMBs)
	pt.lastRender = now
	pt.hasPrintedLine = true
}

func (pt *progressTracker) render(speedMBs float64) {
	if pt.total <= 0 {
		if pt.status != "" {
			fmt.Printf("\r   📦 [Ollama] Status: %-50s", pt.status)
		}
		return
	}

	pct := float64(pt.completed) / float64(pt.total)
	if pct > 1.0 {
		pct = 1.0
	} else if pct < 0 {
		pct = 0
	}

	const barWidth = 24
	filled := int(pct * float64(barWidth))
	if filled > barWidth {
		filled = barWidth
	}
	empty := barWidth - filled
	if empty < 0 {
		empty = 0
	}

	bar := strings.Repeat("█", filled) + strings.Repeat("░", empty)

	etaStr := "--:--"
	if speedMBs > 0.05 && pt.completed < pt.total {
		remainingBytes := float64(pt.total - pt.completed)
		remainingSec := int(remainingBytes / (speedMBs * 1024 * 1024))
		if remainingSec < 3600 {
			etaStr = fmt.Sprintf("%02dm%02ds", remainingSec/60, remainingSec%60)
		} else {
			etaStr = fmt.Sprintf("%02dh%02dm", remainingSec/3600, (remainingSec%3600)/60)
		}
	}

	completedMB := float64(pt.completed) / (1024 * 1024)
	totalMB := float64(pt.total) / (1024 * 1024)

	var sizeFormat string
	if totalMB >= 1024 {
		sizeFormat = fmt.Sprintf("%5.2f/%5.2f GB", completedMB/1024, totalMB/1024)
	} else {
		sizeFormat = fmt.Sprintf("%5.1f/%5.1f MB", completedMB, totalMB)
	}

	statusDisplay := pt.status
	if len(statusDisplay) > 16 {
		statusDisplay = statusDisplay[:16]
	}

	// \r rewrites line in place without scrolling
	fmt.Printf("\r   📦 [Ollama] %-14s [%s] %5.1f%% (%s) %6.1f MB/s ETA: %-6s",
		statusDisplay, bar, pct*100, sizeFormat, speedMBs, etaStr)
}

func (pt *progressTracker) finish() {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	if pt.hasPrintedLine {
		pt.render(pt.lastSpeed)
		fmt.Println()
		pt.hasPrintedLine = false
	}
}

type progressReader struct {
	io.Reader
	total      int64
	completed  int64
	onProgress func(completed int64)
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.Reader.Read(p)
	pr.completed += int64(n)
	if pr.onProgress != nil {
		pr.onProgress(pr.completed)
	}
	return n, err
}

// normalizeOllamaModel maps generic or legacy Gemma identifiers to the 4-bit quantized Ollama model tag.
func normalizeOllamaModel(modelIdentifier string) string {
	trimmed := strings.TrimSpace(modelIdentifier)
	switch strings.ToLower(trimmed) {
	case "", "google/gemma-4-26b-it", "gemma-4-26b-it", "gemma4:26b":
		return DefaultOllamaModel
	default:
		return trimmed
	}
}

// ollamaEnv builds the isolated environment variables for Ollama, confining models to LLM_HOME/models,
// binding to the target port (11180), enabling cross-origin access (CORS), enforcing single-concurrency pulls,
// and disabling self-updates.
func ollamaEnv(aiPort string) ([]string, error) {
	if strings.TrimSpace(aiPort) == "" {
		aiPort = DefaultOllamaPort
	}
	if flagOllamaMaxPulls < 1 {
		flagOllamaMaxPulls = 1
	}
	if flagOllamaNumParallel < 1 {
		flagOllamaNumParallel = 1
	}
	if flagOllamaMaxLoadedModels < 1 {
		flagOllamaMaxLoadedModels = 1
	}

	modelsDir, err := GetLLMModelsDir()
	if err != nil {
		return nil, err
	}
	ollamaDir, err := GetOllamaDir()
	if err != nil {
		return nil, err
	}
	llmHome := GetLLMHomeDir()
	hostAddr := fmt.Sprintf("127.0.0.1:%s", aiPort)

	noUpdateVal := "0"
	updateCheckVal := "1"
	if flagOllamaNoUpdate {
		noUpdateVal = "1"
		updateCheckVal = "0"
	}

	env := os.Environ()
	env = append(env,
		fmt.Sprintf("HOME=%s", llmHome),
		fmt.Sprintf("USERPROFILE=%s", llmHome),
		fmt.Sprintf("OLLAMA_MODELS=%s", modelsDir),
		fmt.Sprintf("OLLAMA_HOST=%s", hostAddr),
		"OLLAMA_ORIGINS=*",
		fmt.Sprintf("OLLAMA_NO_UPDATE=%s", noUpdateVal),
		fmt.Sprintf("OLLAMA_UPDATE_CHECK=%s", updateCheckVal),
		fmt.Sprintf("OLLAMA_NUM_PARALLEL=%d", flagOllamaNumParallel),
		fmt.Sprintf("OLLAMA_MAX_LOADED_MODELS=%d", flagOllamaMaxLoadedModels),
		fmt.Sprintf("OLLAMA_MAX_CONCURRENCY=%d", flagOllamaMaxPulls),
		"OLLAMA_MAX_QUEUE=64",
		"OLLAMA_NOPRUNE=1",
		"DO_NOT_TRACK=1",
	)

	// Ensure bundled libraries (such as lib/ollama on Linux/macOS) are resolved without root ldconfig
	libDir := filepath.Join(ollamaDir, "lib", "ollama")
	if runtime.GOOS == "linux" {
		if existingLD := os.Getenv("LD_LIBRARY_PATH"); existingLD != "" {
			env = append(env, fmt.Sprintf("LD_LIBRARY_PATH=%s:%s", libDir, existingLD))
		} else {
			env = append(env, fmt.Sprintf("LD_LIBRARY_PATH=%s", libDir))
		}
	} else if runtime.GOOS == "darwin" {
		if existingDYLD := os.Getenv("DYLD_LIBRARY_PATH"); existingDYLD != "" {
			env = append(env, fmt.Sprintf("DYLD_LIBRARY_PATH=%s:%s", libDir, existingDYLD))
		} else {
			env = append(env, fmt.Sprintf("DYLD_LIBRARY_PATH=%s", libDir))
		}
	}
	return env, nil
}

// findOllamaBin locates the platform-specific Ollama executable strictly inside LLM_HOME/ollama.
func findOllamaBin() string {
	ollamaDir, err := GetOllamaDir()
	if err != nil {
		return ""
	}
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = []string{
			filepath.Join(ollamaDir, "ollama.exe"),
			filepath.Join(ollamaDir, "bin", "ollama.exe"),
			filepath.Join(ollamaDir, "lib", "ollama", "ollama.exe"),
		}
	} else if runtime.GOOS == "darwin" {
		candidates = []string{
			filepath.Join(ollamaDir, "bin", "ollama"),
			filepath.Join(ollamaDir, "ollama"),
			filepath.Join(ollamaDir, "Ollama.app", "Contents", "Resources", "ollama"),
		}
	} else {
		candidates = []string{
			filepath.Join(ollamaDir, "bin", "ollama"),
			filepath.Join(ollamaDir, "ollama"),
		}
	}

	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Size() > 1024*1024 {
			return c
		}
	}
	return ""
}

type ollamaDownloadCandidate struct {
	url string
	ext string
}

//go:embed resources/ollama.properties
var embeddedOllamaProps []byte

func parseOllamaProperties(data []byte, dst map[string]string) {
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		if key != "" && val != "" {
			dst[key] = val
		}
	}
}

func inferArchiveExt(rawURL string) string {
	clean := strings.ToLower(strings.SplitN(strings.SplitN(rawURL, "?", 2)[0], "#", 2)[0])
	switch {
	case strings.HasSuffix(clean, ".tar.zst"):
		return ".tar.zst"
	case strings.HasSuffix(clean, ".zip"):
		return ".zip"
	case strings.HasSuffix(clean, ".tar.gz"), strings.HasSuffix(clean, ".tgz"):
		return ".tgz"
	default:
		return ".tgz"
	}
}

func resolveOllamaDownloadCandidates(goos, goarch string) []ollamaDownloadCandidate {
	props := make(map[string]string)
	parseOllamaProperties(embeddedOllamaProps, props)
	if extBytes, _, cerr := shared.FindAndLoadContents(".", "ollama.properties"); cerr == nil && len(extBytes) > 0 {
		parseOllamaProperties(extBytes, props)
	}
	raw := props[strings.ToLower(goos+"."+goarch)]
	if raw == "" {
		raw = props[strings.ToLower(goos)]
	}
	var out []ollamaDownloadCandidate
	for _, tok := range strings.Split(raw, ",") {
		if u := strings.TrimSpace(tok); u != "" {
			out = append(out, ollamaDownloadCandidate{url: u, ext: inferArchiveExt(u)})
		}
	}
	return out
}

// ensureOllama checks for the isolated non-superuser Ollama binary in LLM_HOME/ollama
// and downloads/extracts it if missing.
func ensureOllama(ctx context.Context) (string, error) {
	ollamaDir, err := GetOllamaDir()
	if err != nil {
		return "", err
	}
	fmt.Printf("🔍 [Ollama] Checking isolated installation in %s...\n", ollamaDir)

	if bin := findOllamaBin(); bin != "" {
		fmt.Printf("✅ [Ollama] Found existing standalone binary: %s\n", bin)
		return bin, nil
	}

	downloadCandidates := resolveOllamaDownloadCandidates(runtime.GOOS, runtime.GOARCH)
	if len(downloadCandidates) == 0 {
		return "", fmt.Errorf("unsupported OS/Architecture combination for standalone Ollama: %s/%s", runtime.GOOS, runtime.GOARCH)
	}

	var archivePath, archiveExt string
	var lastErr error
	for _, cand := range downloadCandidates {
		tmpPath := filepath.Join(GetLLMHomeDir(), "ollama_bundle"+cand.ext)
		_ = os.Remove(tmpPath)
		fmt.Printf("⬇️  [Ollama] Not installed. Downloading standalone package (%s/%s) from %s...\n", runtime.GOOS, runtime.GOARCH, cand.url)
		if derr := downloadFile(ctx, cand.url, tmpPath); derr != nil {
			_ = os.Remove(tmpPath)
			lastErr = fmt.Errorf("failed to download standalone ollama from %s: %w", cand.url, derr)
			continue
		}
		archivePath = tmpPath
		archiveExt = cand.ext
		break
	}
	if archivePath == "" {
		return "", lastErr
	}
	defer os.Remove(archivePath)

	fmt.Printf("📂 [Ollama] Extracting archive (%s) into %s...\n", archiveExt, ollamaDir)
	switch archiveExt {
	case ".zip":
		if err := unzip(archivePath, ollamaDir); err != nil {
			return "", fmt.Errorf("failed to extract ollama zip archive: %w", err)
		}
	case ".tar.zst":
		if err := extractTarZst(archivePath, ollamaDir); err != nil {
			return "", fmt.Errorf("failed to extract ollama tar.zst archive: %w", err)
		}
	default:
		if err := extractTarGz(archivePath, ollamaDir); err != nil {
			return "", fmt.Errorf("failed to extract ollama tar.gz archive: %w", err)
		}
	}

	bin := findOllamaBin()
	if bin == "" {
		return "", fmt.Errorf("ollama binary could not be located inside %s after extraction", ollamaDir)
	}
	_ = os.Chmod(bin, 0755)
	if runtime.GOOS == "darwin" {
		_ = exec.Command("xattr", "-d", "com.apple.quarantine", bin).Run()
	}
	fmt.Printf("✅ [Ollama] Standalone installation complete: %s\n", bin)
	return bin, nil
}

// isOllamaRunning checks if the Ollama daemon is already responsive at baseURL.
func isOllamaRunning(ctx context.Context, baseURL string) bool {
	client := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/tags", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// startOllamaDaemon launches `ollama serve` in the background if not already listening on aiPort.
func startOllamaDaemon(ctx context.Context, ollamaBin, aiPort string) (*exec.Cmd, string, error) {
	if strings.TrimSpace(aiPort) == "" {
		aiPort = DefaultOllamaPort
	}
	upstreamURL := fmt.Sprintf("http://127.0.0.1:%s", aiPort)

	if isOllamaRunning(ctx, upstreamURL) {
		fmt.Printf("✅ [Ollama] Daemon is already online and listening at %s\n", upstreamURL)
		return nil, upstreamURL, nil
	}

	modelsDir, err := GetLLMModelsDir()
	if err != nil {
		return nil, "", err
	}
	ollamaDir, err := GetOllamaDir()
	if err != nil {
		return nil, "", err
	}
	env, err := ollamaEnv(aiPort)
	if err != nil {
		return nil, "", err
	}

	fmt.Printf("🚀 [Ollama] Starting isolated daemon on %s (modelsDir=%s, noUpdate=%v, maxPulls=%d, numParallel=%d)...\n",
		upstreamURL, modelsDir, flagOllamaNoUpdate, flagOllamaMaxPulls, flagOllamaNumParallel)

	cmd := exec.CommandContext(ctx, ollamaBin, "serve")
	cmd.Dir = ollamaDir
	cmd.Env = env

	logPath := filepath.Join(GetLLMHomeDir(), "ollama_daemon.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err == nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	} else {
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
	}

	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil, "", fmt.Errorf("failed to start ollama daemon: %w", err)
	}

	processExited := make(chan error, 1)
	go func() {
		processExited <- cmd.Wait()
	}()

	for i := 0; i < 60; i++ {
		select {
		case <-ctx.Done():
			KillProcessTree(cmd)
			return nil, "", ctx.Err()
		case exitErr := <-processExited:
			var logTail string
			if logBytes, rerr := os.ReadFile(logPath); rerr == nil && len(logBytes) > 0 {
				lines := strings.Split(strings.TrimSpace(string(logBytes)), "\n")
				start := len(lines) - 8
				if start < 0 {
					start = 0
				}
				logTail = "\nOllama logs:\n  " + strings.Join(lines[start:], "\n  ")
			}
			return nil, "", fmt.Errorf("ollama daemon exited prematurely: %v%s", exitErr, logTail)
		default:
			if isOllamaRunning(ctx, upstreamURL) {
				fmt.Printf("✅ [Ollama] Daemon is online and healthy at %s (PID: %d)\n", upstreamURL, cmd.Process.Pid)
				return cmd, upstreamURL, nil
			}
			time.Sleep(500 * time.Millisecond)
		}
	}

	KillProcessTree(cmd)
	return nil, "", fmt.Errorf("ollama server health check timed out on %s (see %s)", upstreamURL, logPath)
}

// isOllamaModelPresent queries the local Ollama daemon to check if the target model is already downloaded in LLM_HOME/models.
func isOllamaModelPresent(ctx context.Context, baseURL, modelName string) (bool, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/tags", nil)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("unexpected status code checking tags: %d", resp.StatusCode)
	}

	var payload struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return false, err
	}

	targetLower := strings.ToLower(modelName)
	defaultLower := strings.ToLower(DefaultOllamaModel)
	for _, m := range payload.Models {
		nameLower := strings.ToLower(m.Name)
		modLower := strings.ToLower(m.Model)
		if nameLower == targetLower || modLower == targetLower ||
			strings.TrimSuffix(nameLower, ":latest") == targetLower {
			return true, nil
		}
		if targetLower == defaultLower &&
			(strings.HasPrefix(nameLower, "gemma4:26b") || strings.HasPrefix(nameLower, "gemma-4-26b-it")) {
			return true, nil
		}
	}
	return false, nil
}

// provisionOfflineManifest registers a local blob or GGUF file directly into Ollama's manifest registry
// without requiring an internet connection.
func provisionOfflineManifest(ctx context.Context, ollamaBin, aiPort, targetModel, blobFilePath string) error {
	ollamaDir, err := GetOllamaDir()
	if err != nil {
		return err
	}
	env, err := ollamaEnv(aiPort)
	if err != nil {
		return err
	}
	fmt.Printf("🔄 [Ollama] Offline recovery: Rebuilding manifest from local file %s...\n", filepath.Base(blobFilePath))
	modelfilePath := filepath.Join(ollamaDir, "Modelfile.recovery")
	// Convert backslashes to forward slashes so Windows paths aren't corrupted by Modelfile escape syntax
	cleanBlobPath := filepath.ToSlash(blobFilePath)
	if err := os.WriteFile(modelfilePath, []byte(fmt.Sprintf("FROM %q\n", cleanBlobPath)), 0644); err != nil {
		return fmt.Errorf("failed to write recovery Modelfile: %w", err)
	}
	defer os.Remove(modelfilePath)

	cmd := exec.CommandContext(ctx, ollamaBin, "create", targetModel, "-f", modelfilePath)
	cmd.Dir = ollamaDir
	cmd.Env = env
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// pullOllamaModelIfNeeded enforces single-concurrency model pulling (via ollamaPullMu),
// checks if the model exists in LLM_HOME/models, and pulls it with progress logs if missing.
func pullOllamaModelIfNeeded(ctx context.Context, ollamaBin, baseURL, aiPort, modelIdentifier string) error {
	// Strictly serialize pulls so concurrent callers never trigger simultaneous downloads
	ollamaPullMu.Lock()
	defer ollamaPullMu.Unlock()

	modelsDir, err := GetLLMModelsDir()
	if err != nil {
		return err
	}
	targetModel := normalizeOllamaModel(modelIdentifier)
	fmt.Printf("🔍 [Ollama] Checking if model [%s] is already available in %s...\n", targetModel, modelsDir)

	present, err := isOllamaModelPresent(ctx, baseURL, targetModel)
	if err == nil && present {
		fmt.Printf("✅ [Ollama] Model [%s] is already present. Nothing to download.\n", targetModel)
		return nil
	}

	// 1. If the user provided a direct file path via the -modelId flag
	if ollamaBin != "" {
		if info, err := os.Stat(modelIdentifier); err == nil && !info.IsDir() {
			return provisionOfflineManifest(ctx, ollamaBin, aiPort, targetModel, modelIdentifier)
		}
	}

	// 2. Auto-detect orphaned model weights blob (> 2GB) in LLM_HOME/models/blobs for default model only
	if ollamaBin != "" && targetModel == DefaultOllamaModel {
		blobsDir := filepath.Join(modelsDir, "blobs")
		var largestBlob string
		var maxSize int64

		_ = filepath.Walk(blobsDir, func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && info.Size() > maxSize {
				maxSize = info.Size()
				largestBlob = path
			}
			return nil
		})

		// If we found the ~16GB file (e.g. sha256-a8bdd...), rebuild manifest offline
		if maxSize > 2*1024*1024*1024 { // > 2 GB threshold
			fmt.Printf("⚠️  [Ollama] Manifest missing, but found %.1f GB blob on disk. Rebuilding manifest offline...\n", float64(maxSize)/(1024*1024*1024))
			if err := provisionOfflineManifest(ctx, ollamaBin, aiPort, targetModel, largestBlob); err == nil {
				fmt.Printf("✅ [Ollama] Offline manifest populated successfully.\n")
				if targetModel != "gemma4:26b" {
					_ = aliasOllamaModel(ctx, baseURL, targetModel, "gemma4:26b")
				}
				return nil
			}
			fmt.Printf("⚠️  [Ollama] Offline recovery failed, falling back to network pull...\n")
		}
	}

	candidates := []string{targetModel}
	if targetModel == DefaultOllamaModel {
		candidates = []string{
			"gemma4:26b-it-q4_K_M",
			"gemma4:26b",
			"hf.co/google/gemma-4-26b-it-GGUF:Q4_K_M",
		}
	}

	var lastErr error
	for idx, candidate := range candidates {
		fmt.Printf("⬇️  [Ollama] Pulling model candidate [%d/%d] %q (concurrency=1)...\n", idx+1, len(candidates), candidate)
		if pullErr := executeModelPullWithProgress(ctx, baseURL, ollamaBin, aiPort, candidate); pullErr == nil {
			fmt.Printf("✅ [Ollama] Successfully pulled model %q into %s\n", candidate, modelsDir)
			if candidate != targetModel {
				fmt.Printf("🔗 [Ollama] Aliasing %q -> %q...\n", candidate, targetModel)
				_ = aliasOllamaModel(ctx, baseURL, candidate, targetModel)
			}
			if targetModel == DefaultOllamaModel && candidate != "gemma4:26b" {
				_ = aliasOllamaModel(ctx, baseURL, candidate, "gemma4:26b")
			}
			return nil
		} else {
			fmt.Printf("\n⚠️  [Ollama] Candidate %q pull attempt did not succeed: %v\n", candidate, pullErr)
			lastErr = pullErr
		}
	}

	return fmt.Errorf("failed to pull model %q (last error: %v)", targetModel, lastErr)
}

func executeModelPullWithProgress(ctx context.Context, baseURL, ollamaBin, aiPort, modelTag string) error {
	reqBody, _ := json.Marshal(map[string]any{
		"model":  modelTag,
		"stream": true,
	})
	var httpPullErr error
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/pull", bytes.NewReader(reqBody))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: 4 * time.Hour}
		resp, doErr := client.Do(req)
		if doErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				dec := json.NewDecoder(resp.Body)
				tracker := newProgressTracker()
				lastStatus := ""
				for {
					var evt struct {
						Status    string `json:"status"`
						Digest    string `json:"digest"`
						Completed int64  `json:"completed"`
						Total     int64  `json:"total"`
						Error     string `json:"error"`
					}
					if err := dec.Decode(&evt); err != nil {
						if err == io.EOF {
							tracker.finish()
							return nil
						}
						httpPullErr = err
						break
					}
					if evt.Error != "" {
						tracker.finish()
						return fmt.Errorf("ollama pull error: %s", evt.Error)
					}
					if evt.Total > 0 {
						tracker.update(evt.Status, evt.Digest, evt.Completed, evt.Total)
					} else if evt.Status != "" && evt.Status != lastStatus {
						lastStatus = evt.Status
						tracker.finish()
						fmt.Printf("   📦 [Ollama] %s\n", evt.Status)
					}
				}
				tracker.finish()
			} else {
				httpPullErr = fmt.Errorf("ollama HTTP pull returned status %d", resp.StatusCode)
			}
		} else {
			httpPullErr = doErr
		}
	} else {
		httpPullErr = err
	}

	// Fallback to CLI pull only when an ollama binary is available
	cliBin := ollamaBin
	if cliBin == "" {
		if pathBin, lookErr := exec.LookPath("ollama"); lookErr == nil {
			cliBin = pathBin
		}
	}
	if cliBin == "" {
		if httpPullErr != nil {
			return httpPullErr
		}
		return fmt.Errorf("ollama binary not found for CLI pull fallback")
	}
	ollamaDir, err := GetOllamaDir()
	if err != nil {
		return err
	}
	env, err := ollamaEnv(aiPort)
	if err != nil {
		return err
	}
	fmt.Printf("\n🔄 [Ollama] Running CLI pull for %q...\n", modelTag)
	pullCmd := exec.CommandContext(ctx, cliBin, "pull", modelTag)
	pullCmd.Dir = ollamaDir
	pullCmd.Env = env
	pullCmd.Stdout = os.Stdout
	pullCmd.Stderr = os.Stderr
	return pullCmd.Run()
}

func aliasOllamaModel(ctx context.Context, baseURL, sourceTag, destTag string) error {
	reqBody, _ := json.Marshal(map[string]string{
		"source":      sourceTag,
		"destination": destTag,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/copy", bytes.NewReader(reqBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

func downloadFile(ctx context.Context, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "valluvapp-vappu")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("bad status: %s", resp.Status)
	}

	out, err := os.Create(dest)
	if err != nil {
		return err
	}

	if resp.ContentLength > 0 {
		tracker := newProgressTracker()
		defer tracker.finish()
		pr := &progressReader{
			Reader: resp.Body,
			total:  resp.ContentLength,
			onProgress: func(completed int64) {
				tracker.update("downloading", filepath.Base(dest), completed, resp.ContentLength)
			},
		}
		_, err = io.Copy(out, pr)
	} else {
		_, err = io.Copy(out, resp.Body)
	}
	if cerr := out.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dest)
	}
	return err
}

// unzip safely extracts a zip archive while guarding against Zip Slip path traversal vulnerabilities.
func unzip(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()

	cleanDest := filepath.Clean(dest)

	for _, f := range r.File {
		fpath := filepath.Join(cleanDest, f.Name)
		if !strings.HasPrefix(fpath, cleanDest+string(os.PathSeparator)) && fpath != cleanDest {
			return fmt.Errorf("illegal file path in archive (zip slip attempt): %s", f.Name)
		}

		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(fpath, 0755); err != nil {
				return err
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(fpath), 0755); err != nil {
			return err
		}

		rc, err := f.Open()
		if err != nil {
			return err
		}

		outFile, err := os.OpenFile(fpath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
		if err != nil {
			rc.Close()
			return err
		}

		_, copyErr := io.Copy(outFile, rc)
		outFile.Close()
		rc.Close()

		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

// extractTarGz safely extracts a tar.gz archive into dest.
func extractTarGz(src, dest string) error {
	file, err := os.Open(src)
	if err != nil {
		return err
	}
	defer file.Close()

	gzr, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gzr.Close()

	return extractTar(gzr, dest)
}

// extractTarZst safely extracts a zstd-compressed tar archive (.tar.zst) into dest.
func extractTarZst(src, dest string) error {
	file, err := os.Open(src)
	if err != nil {
		return err
	}
	defer file.Close()

	zr, err := zstd.NewReader(file)
	if err != nil {
		return err
	}
	defer zr.Close()

	return extractTar(zr, dest)
}

// extractTar safely extracts tar entries from r into dest while guarding against Tar Slip traversal.
func extractTar(r io.Reader, dest string) error {
	tr := tar.NewReader(r)
	cleanDest := filepath.Clean(dest)

	isWithinDest := func(p string) bool {
		return p == cleanDest || strings.HasPrefix(p, cleanDest+string(os.PathSeparator))
	}

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		target := filepath.Join(cleanDest, header.Name)
		if !isWithinDest(target) {
			return fmt.Errorf("illegal file path in tar archive (tar slip attempt): %s", header.Name)
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			_ = os.Remove(target)
			mode := os.FileMode(header.Mode)
			if mode == 0 {
				mode = 0644
			}
			outFile, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(outFile, tr); err != nil {
				outFile.Close()
				return err
			}
			if err := outFile.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			resolved := header.Linkname
			if !filepath.IsAbs(resolved) {
				resolved = filepath.Join(filepath.Dir(target), header.Linkname)
			}
			if !isWithinDest(filepath.Clean(resolved)) {
				return fmt.Errorf("illegal symlink target in tar archive: %s -> %s", header.Name, header.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(header.Linkname, target); err != nil {
				return err
			}
		case tar.TypeLink:
			linkTarget := filepath.Join(cleanDest, header.Linkname)
			if !isWithinDest(linkTarget) {
				return fmt.Errorf("illegal hardlink target in tar archive: %s -> %s", header.Name, header.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Link(linkTarget, target); err != nil {
				return err
			}
		}
	}
	return nil
}
