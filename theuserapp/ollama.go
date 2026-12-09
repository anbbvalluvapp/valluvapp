// Package main provides the desktop host runtime for ValluvApp.
// This file hosts public exported methods, constants, and path resolvers
// for managing the isolated, self-contained Ollama lifecycle.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	DefaultOllamaPort            = "11180"
	DefaultOllamaModel           = "gemma4:26b-it-q4_K_M"
	DefaultOllamaMaxPulls        = 1
	DefaultOllamaNumParallel     = 1
	DefaultOllamaMaxLoadedModels = 1
)

// GetLLMHomeDir returns the dedicated LLM runtime and model home directory
// nested within the application's configuration path (~/.config/valluvapp/llmhome or equivalent).
func GetLLMHomeDir() string {
	var baseDir string
	if runtime.GOOS == "windows" {
		baseDir = os.Getenv("LOCALAPPDATA")
		if baseDir == "" {
			baseDir = os.Getenv("APPDATA")
		}
	} else {
		baseDir = os.Getenv("XDG_CONFIG_HOME")
		if baseDir == "" {
			home, _ := os.UserHomeDir()
			baseDir = filepath.Join(home, ".config")
		}
	}
	if baseDir == "" {
		home, _ := os.UserHomeDir()
		baseDir = home
	}
	llmHome := filepath.Join(baseDir, "valluvapp", "llmhome")
	_ = os.MkdirAll(llmHome, 0755)
	return llmHome
}

// GetLLMModelsDir returns the dedicated models storage directory inside llmhome (~/.config/valluvapp/llmhome/models).
func GetLLMModelsDir() (string, error) {
	modelsDir := filepath.Join(GetLLMHomeDir(), "models")
	if err := os.MkdirAll(modelsDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create LLM models directory %s: %w", modelsDir, err)
	}
	return modelsDir, nil
}

// GetOllamaDir returns the isolated non-superuser Ollama installation directory (LLM_HOME/ollama).
func GetOllamaDir() (string, error) {
	ollamaDir := filepath.Join(GetLLMHomeDir(), "ollama")
	if err := os.MkdirAll(ollamaDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create Ollama directory %s: %w", ollamaDir, err)
	}
	return ollamaDir, nil
}

// KillProcessTree cleanly terminates a process and all its spawned child processes
// across Windows, Linux, and macOS.
func KillProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if runtime.GOOS == "windows" {
		// taskkill /F /T terminates the process and any child processes created by it
		_ = exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid)).Run()
	} else {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		time.Sleep(100 * time.Millisecond)
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
}

// StartManagedOllamaServer idempotently installs an isolated Ollama runtime into LLM_HOME/ollama if missing,
// starts the Ollama server on aiPort (default 11180) with self-updates disabled, and pulls the 4-bit
// gemma-4-26b-it model into LLM_HOME/models (with single-pull concurrency) if not already present.
func StartManagedOllamaServer(ctx context.Context, modelIdentifier, aiPort string) (*exec.Cmd, string, error) {
	ollamaMu.Lock()
	defer ollamaMu.Unlock()

	if strings.TrimSpace(aiPort) == "" {
		aiPort = DefaultOllamaPort
	}

	// Idempotent fast-path: if already running, verify model if specified and return
	if activeUpstreamURL != "" && isOllamaRunning(ctx, activeUpstreamURL) {
		fmt.Printf("ℹ️  [Ollama] Managed instance already active at %s.\n", activeUpstreamURL)
		if strings.TrimSpace(modelIdentifier) != "" {
			if err := pullOllamaModelIfNeeded(ctx, findOllamaBin(), activeUpstreamURL, aiPort, modelIdentifier); err != nil {
				return nil, "", fmt.Errorf("failed to provision model in ollama: %w", err)
			}
		}
		return activeOllamaCmd, activeUpstreamURL, nil
	}

	// Reuse any Ollama daemon already listening on aiPort before downloading a redundant binary
	upstreamURL := fmt.Sprintf("http://127.0.0.1:%s", aiPort)
	if isOllamaRunning(ctx, upstreamURL) {
		fmt.Printf("✅ [Ollama] Daemon is already online and listening at %s (reusing existing instance).\n", upstreamURL)
		if err := pullOllamaModelIfNeeded(ctx, findOllamaBin(), upstreamURL, aiPort, modelIdentifier); err != nil {
			return nil, "", fmt.Errorf("failed to provision model in ollama: %w", err)
		}
		activeUpstreamURL = upstreamURL
		return nil, upstreamURL, nil
	}

	fmt.Printf("⚙️  [Ollama] Initializing local LLM environment in %s...\n", GetLLMHomeDir())

	ollamaBin, err := ensureOllama(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("failed to ensure isolated ollama installation: %w", err)
	}

	cmd, upstreamURL, err := startOllamaDaemon(ctx, ollamaBin, aiPort)
	if err != nil {
		return nil, "", fmt.Errorf("failed to start ollama server process: %w", err)
	}

	if err := pullOllamaModelIfNeeded(ctx, ollamaBin, upstreamURL, aiPort, modelIdentifier); err != nil {
		if cmd != nil && cmd.Process != nil {
			KillProcessTree(cmd)
		}
		return nil, "", fmt.Errorf("failed to provision model in ollama: %w", err)
	}

	activeOllamaCmd = cmd
	activeUpstreamURL = upstreamURL

	if cmd != nil {
		go func(c *exec.Cmd) {
			<-ctx.Done()
			if c != nil && c.Process != nil {
				fmt.Println("\n🛑 [Ollama] Context cancelled/terminated. Stopping isolated Ollama daemon...")
				KillProcessTree(c)
			}
		}(cmd)
	}

	fmt.Printf("🎉 [Ollama] Ready! Listening on %s with model [%s]\n", upstreamURL, normalizeOllamaModel(modelIdentifier))
	return cmd, upstreamURL, nil
}
