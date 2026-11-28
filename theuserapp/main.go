package main

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var (
	Version   = "1.0.0"
	BuiltAt   = "local-build"
	GoVersion = "unknown"
)

//go:embed dist/*
var distFS embed.FS

func main() {
	uiPort := flag.String("uiPort", getEnv("VAPP_UI_PORT", "11080"), "Port for serving embedded user interface")
	aiPort := flag.String("aiPort", getEnv("VAPP_AI_PORT", DefaultOllamaPort), "Port for local Gemma4 MoE daemon")
	serverURL := flag.String("serverUrl", getEnv("VAPP_SERVER_URL", "http://127.0.0.1:8000"), "Central server base URL")
	remote := flag.Bool("remote", false, "Force REMOTE mode (direct integration with backend agentmodule at serverUrl)")
	local := flag.Bool("local", false, "Force LOCAL mode (runs on-device Gemma4 MoE model with Ollama)")
	ollama := flag.Bool("ollama", getEnvBool("VAPP_OLLAMA", false), "Use ollama in local mode (env: VAPP_OLLAMA, default: false)")
	modelId := flag.String("modelId", getEnv("VAPP_MODEL_ID", DefaultOllamaModel), "Ollama model identifier")
	tenantsDir := flag.String("tenantsDir", "", "Custom folder for external per-tenant CSS overrides (default: ./tenantthemes in execution folder)")

	flag.Usage = func() {
		fmt.Printf("ValluvApp Desktop Host (vappu.exe v%s)\n\n", Version)
		fmt.Printf("Usage: %s [flags]\n\n", filepath.Base(os.Args[0]))
		fmt.Println("Flags:")
		fmt.Println("  -remote         Direct integration with backend agentmodule at serverUrl (default)")
		fmt.Println("  -local          Run Gemma4 MoE model locally on device with Ollama (requires 16GB+ RAM)")
		fmt.Println("  -ollama         Alias for -local (runs Gemma4 MoE model locally with Ollama)")
		fmt.Println("  -serverUrl      Central server URL (default: http://127.0.0.1:8000)")
		fmt.Println("  -uiPort         Port for embedded web UI (default: 11080)")
		fmt.Println("  -aiPort         Port for local AI daemon (default: 11180)")
		fmt.Println("  -modelId        Identifier of the model (default: " + DefaultOllamaModel + ")")
		fmt.Println("  -tenantsDir     Fallback directory for per-tenant CSS if tenantthemes/ is not in execution folder")
		fmt.Println("  -ollamaMaxPulls Max concurrent Ollama model pulls (env: VAPP_OLLAMA_MAX_PULLS, default: 1)")
		fmt.Println("  -ollamaNumParallel Max parallel Ollama requests (env: VAPP_OLLAMA_NUM_PARALLEL, default: 1)")
		fmt.Println("  -ollamaMaxLoadedModels Max loaded Ollama models (env: VAPP_OLLAMA_MAX_LOADED_MODELS, default: 1)")
		fmt.Println("  -ollamaNoUpdate Disable Ollama update checks (env: VAPP_OLLAMA_NO_UPDATE, default: true)")
		fmt.Println("  -help, --help   Show this help message")
	}
	flag.Parse()

	if *ollama {
		*local = true
	}
	activeMode := resolveMode(*remote, *local, *serverURL)
	isRemote := (activeMode == "remote")

	modeName := "LOCAL (Ollama - Gemma4 MoE)"
	var err error
	var ollamaCmd *exec.Cmd

	if isRemote {
		modeName = fmt.Sprintf("REMOTE (Direct integration to %s)", *serverURL)
	} else {
		modelIdVal := *modelId
		if modelIdVal == "" {
			modelIdVal = DefaultOllamaModel
		}
		ollamaCmd, _, err = StartManagedOllamaServer(context.Background(), modelIdVal, *aiPort)
		if err != nil {
			if *local {
				fmt.Fprintf(os.Stderr, "Fatal: failed to initialize local Ollama stack: %v\n", err)
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "Warning: local Ollama stack unavailable (%v); falling back to REMOTE mode (%s).\n", err, *serverURL)
			activeMode = "remote"
			isRemote = true
			modeName = fmt.Sprintf("REMOTE (Fallback to %s)", *serverURL)
		}
		// Additional safety net: explicit defer block for unhandled panics
		defer func() {
			if ollamaCmd != nil && ollamaCmd.Process != nil {
				KillProcessTree(ollamaCmd)
			}
		}()
	}

	fmt.Printf("\n======================================================\n")
	fmt.Printf("⚡ ValluvApp Desktop Host (UserApp v%s)\n", Version)
	fmt.Printf("   Built: %s | Go: %s\n", BuiltAt, GoVersion)
	fmt.Printf("------------------------------------------------------\n")
	fmt.Printf("🤖 AI Engine Mode  : %s\n", modeName)
	fmt.Printf("🌐 Embedded Web UI : http://127.0.0.1:%s\n", *uiPort)
	fmt.Printf("🔗 Central Server  : %s\n", *serverURL)
	if !isRemote && *modelId != "" {
		fmt.Printf("📦 Local Model     : %s\n", *modelId)
	}
	tenantDirInfo := *tenantsDir
	if tenantDirInfo == "" {
		tenantDirInfo = os.Getenv("VAPP_TENANT_DIR")
	}
	if tenantDirInfo == "" {
		tenantDirInfo = "auto-discovery (zbuilds/tenant/<mnemonic>/theme.css, ./<mnemonic>/theme.css)"
	}
	fmt.Printf("🎨 Tenant Themes   : %s\n", tenantDirInfo)
	fmt.Printf("======================================================\n\n")

	uiServer := createUIServer(serverURL, uiPort, tenantsDir, activeMode, *aiPort, *modelId)

	go func() {
		if err := uiServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("UI Server error: %v\n", err)
		}
	}()

	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, os.Interrupt, syscall.SIGTERM)
	<-stopChan

	fmt.Println("\nShutting down ValluvApp Desktop Host gracefully...")
	if ollamaCmd != nil && ollamaCmd.Process != nil {
		KillProcessTree(ollamaCmd)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_ = uiServer.Shutdown(ctx)
	fmt.Println("UserApp shutdown complete.")
}

func resolveTenantThemePath(customDir, mnemonic string) string {
	if mnemonic == "" || mnemonic == "." || mnemonic == "/" {
		return ""
	}
	mnemonic = strings.ToLower(mnemonic)

	var candidates []string

	// 1. Explicit -tenantsDir flag
	if customDir != "" {
		candidates = append(candidates,
			filepath.Join(customDir, mnemonic, "theme.css"),
			filepath.Join(customDir, mnemonic+".css"),
		)
	}

	// 2. Standard VAPP_TENANT_DIR environment variable
	if envTenantDir := os.Getenv("VAPP_TENANT_DIR"); envTenantDir != "" {
		candidates = append(candidates,
			filepath.Join(envTenantDir, mnemonic, "theme.css"),
			filepath.Join(envTenantDir, mnemonic+".css"),
		)
	}

	// 3. Container standard mount points
	candidates = append(candidates,
		filepath.Join("/app", "tenants", mnemonic, "theme.css"),
		filepath.Join("/app", "tenant", mnemonic, "theme.css"),
	)

	// 4. Execution working directory (CWD)
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(cwd, "tenants", mnemonic, "theme.css"),
			filepath.Join(cwd, "zbuilds", "tenant", mnemonic, "theme.css"),
			filepath.Join(cwd, "tenant", mnemonic, "theme.css"),
			filepath.Join(cwd, mnemonic, "theme.css"), // Direct local tenant repository/folder
		)
	}

	// 5. Relative to running executable
	if execPath, err := os.Executable(); err == nil {
		execDir := filepath.Dir(execPath)
		candidates = append(candidates,
			filepath.Join(execDir, "tenants", mnemonic, "theme.css"),
			filepath.Join(execDir, "..", "tenants", mnemonic, "theme.css"),
			filepath.Join(execDir, "tenant", mnemonic, "theme.css"),
			filepath.Join(execDir, "..", "zbuilds", "tenant", mnemonic, "theme.css"),
			filepath.Join(execDir, "..", mnemonic, "theme.css"),
		)
	}

	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			if abs, err := filepath.Abs(p); err == nil {
				return abs
			}
			return p
		}
	}
	return ""
}

func createUIServer(serverURL *string, uiPort *string, tenantsDir *string, activeMode string, aiPort string, modelId string) *http.Server {
	subFS, err := fs.Sub(distFS, "dist/theapp")
	if err != nil {
		subFS, err = fs.Sub(distFS, "dist")
		if err != nil {
			log.Fatalf("Fatal: failed to load embedded UI filesystem: %v", err)
		}
	}

	uiMux := http.NewServeMux()

	// Report desktop host AI mode (-remote vs -local) to the embedded UI
	uiMux.HandleFunc("/local-ai/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"online":  true,
			"mode":    activeMode,
			"ai_port": aiPort,
			"model":   modelId,
			"url":     "http://127.0.0.1:" + aiPort,
		})
	})

	// Reverse-proxy /api/ directly to the central server so frontend fetch('/api/...') works seamlessly
	if targetURL, err := url.Parse(*serverURL); err == nil {
		proxy := httputil.NewSingleHostReverseProxy(targetURL)
		proxy.FlushInterval = -1
		uiMux.Handle("/api/", proxy)
	}

	// Serve external tenant styling directly from tenant project or deployment directory:
	// /tenants/<mnemonic>/theme.css (and legacy /tenantthemes/<mnemonic>.css)
	serveTenantCSS := func(w http.ResponseWriter, r *http.Request) {
		clean := strings.Trim(r.URL.Path, "/")
		parts := strings.Split(clean, "/")

		var mnemonic string
		if len(parts) >= 2 {
			if parts[0] == "tenants" || parts[0] == "tenantthemes" {
				mnemonic = strings.TrimSuffix(parts[1], ".css")
			}
		}
		if mnemonic == "" {
			mnemonic = filepath.Base(clean)
			mnemonic = strings.TrimSuffix(mnemonic, ".css")
		}

		if diskPath := resolveTenantThemePath(*tenantsDir, mnemonic); diskPath != "" {
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			http.ServeFile(w, r, diskPath)
			return
		}

		// Fallback to embedded UI assets if bundled
		if mnemonic != "" {
			for _, embeddedName := range []string{
				"tenant/" + mnemonic + "/theme.css",
				"tenants/" + mnemonic + "/theme.css",
				"tenantthemes/" + mnemonic + ".css",
			} {
				if f, err := subFS.Open(embeddedName); err == nil {
					defer f.Close()
					if data, err := io.ReadAll(f); err == nil {
						w.Header().Set("Content-Type", "text/css; charset=utf-8")
						w.Write(data)
						return
					}
				}
			}
		}
		http.NotFound(w, r)
	}
	uiMux.HandleFunc("/tenants/", serveTenantCSS)
	uiMux.HandleFunc("/tenantthemes/", serveTenantCSS)

	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		// Clear any legacy root-scoped auth cookie when index.html is loaded,
		// preserving tenant-scoped (/api/<mnemonic>) session cookies.
		http.SetCookie(w, &http.Cookie{
			Name:     "auth_token",
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
		f, err := subFS.Open("index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()

		stat, err := f.Stat()
		if err != nil {
			http.NotFound(w, r)
			return
		}

		if seeker, ok := f.(io.ReadSeeker); ok {
			http.ServeContent(w, r, "index.html", stat.ModTime(), seeker)
			return
		}

		data, err := io.ReadAll(f)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "index.html", stat.ModTime(), bytes.NewReader(data))
	}

	uiMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Clean and trim the URL path
		cleanPath := strings.Trim(r.URL.Path, "/")

		// Case 1: Root request "/" -> redirect to default tenant
		if cleanPath == "" {
			http.NotFound(w, r)
			return
		}

		parts := strings.Split(cleanPath, "/")

		// Case 2: Direct tenant access (e.g. /ayush or /ayush/) -> redirect to /ayush/theapp/
		if len(parts) == 1 {
			http.Redirect(w, r, fmt.Sprintf("/%s/theapp/", parts[0]), http.StatusFound)
			return
		}

		// Case 3: Valid tenant app route: /<mnemonic>/theapp/...
		if len(parts) >= 2 && parts[1] == "theapp" {
			subPath := strings.Join(parts[2:], "/")

			// If empty subpath (/ayush/theapp/ or /ayush/theapp) -> serve index.html
			if subPath == "" {
				serveIndex(w, r)
				return
			}

			// If the subpath points to tenant-specific or embedded CSS
			if strings.HasSuffix(subPath, ".css") {
				if f, err := subFS.Open(subPath); err == nil {
					defer f.Close()
					data, err := io.ReadAll(f)
					if err == nil {
						w.Header().Set("Content-Type", "text/css; charset=utf-8")
						_, _ = w.Write(data)
						return
					}
				}
				http.NotFound(w, r)
				return
			}

			// If specific asset file is requested (e.g. app.css, assets/index.js)
			if f, err := subFS.Open(subPath); err == nil {
				stat, statErr := f.Stat()
				if statErr == nil && !stat.IsDir() {
					defer f.Close()
					if seeker, ok := f.(io.ReadSeeker); ok {
						http.ServeContent(w, r, filepath.Base(subPath), stat.ModTime(), seeker)
						return
					}
					data, err := io.ReadAll(f)
					if err == nil {
						http.ServeContent(w, r, filepath.Base(subPath), stat.ModTime(), bytes.NewReader(data))
						return
					}
				}
				_ = f.Close()
			}

			// SPA client-side route fallback to index.html
			if !strings.Contains(filepath.Base(subPath), ".") {
				serveIndex(w, r)
				return
			}

			// File with extension not found in embedded FS
			http.NotFound(w, r)
			return
		}

		// If no mnemonic in URL path: no dice!
		http.Error(w, "Access Denied: Missing tenant mnemonic in URL path. Please access via /<mnemonic>/theapp/ (e.g. /ayush/theapp/)", http.StatusBadRequest)
	})

	uiServer := &http.Server{
		Addr:    "127.0.0.1:" + *uiPort,
		Handler: uiMux,
	}
	return uiServer
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	if val := os.Getenv(key); val != "" {
		return strings.EqualFold(val, "true") || val == "1"
	}
	return fallback
}

type AppConfig struct {
	Mode         string    `json:"mode"`
	ConfiguredAt time.Time `json:"configured_at"`
	TotalRAMGB   int       `json:"total_ram_gb"`
}

func getConfigPath() string {
	var baseDir string
	if runtime.GOOS == "windows" {
		baseDir = os.Getenv("LOCALAPPDATA")
		if baseDir == "" {
			baseDir = os.Getenv("APPDATA")
		}
	} else {
		// Linux & macOS XDG standard path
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
	dir := filepath.Join(baseDir, "valluvapp")
	_ = os.MkdirAll(dir, 0755)
	return filepath.Join(dir, "vappu-config.json")
}

func loadConfig() (*AppConfig, error) {
	data, err := os.ReadFile(getConfigPath())
	if err != nil {
		return nil, err
	}
	var cfg AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func saveConfig(cfg *AppConfig) {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err == nil {
		_ = os.WriteFile(getConfigPath(), data, 0644)
	}
}

func resolveMode(flagRemote, flagLocal bool, serverURL string) string {
	// 1. Explicit command line flags override everything
	if flagRemote {
		return "remote"
	}
	if flagLocal {
		return "local"
	}

	// 2. Read saved configuration if previously chosen
	if cfg, err := loadConfig(); err == nil && cfg != nil && cfg.Mode != "" {
		return strings.ToLower(cfg.Mode)
	}

	// 3. First run: inspect system hardware
	ramGB := getTotalRAMGB()
	numCPU := runtime.NumCPU()

	// If machine has < 16 GB RAM, local MoE won't fit comfortably -> default to remote silently
	if ramGB < 16 {
		fmt.Printf("ℹ️  Hardware Detected: %d GB RAM & %d CPU cores (< 16 GB).\n", ramGB, numCPU)
		fmt.Printf("   Configuring default mode to REMOTE (zero local downloads, direct integration with central server agent).\n\n")
		saveConfig(&AppConfig{
			Mode:         "remote",
			ConfiguredAt: time.Now(),
			TotalRAMGB:   ramGB,
		})
		return "remote"
	}

	// Machine has >= 16 GB RAM: capable of local execution!
	fmt.Printf("\n========================================================================\n")
	fmt.Printf("⚡ Welcome to ValluvApp Desktop! (One-time Setup)\n")
	fmt.Printf("------------------------------------------------------------------------\n")
	fmt.Printf("💡 Hardware Detected: %d GB RAM & %d CPU Cores.\n", ramGB, numCPU)
	fmt.Printf("   Your machine has the capacity to run Gemma4 MoE on-device with Ollama!\n\n")
	fmt.Printf("   Default:  [1] REMOTE Mode\n")
	fmt.Printf("             • Zero local disk storage needed.\n")
	fmt.Printf("             • Direct integration with backend agentmodule (%s).\n\n", serverURL)
	fmt.Printf("   Optional: [2] LOCAL Mode\n")
	fmt.Printf("             • Runs Gemma4 MoE on-device via isolated Ollama daemon.\n")
	fmt.Printf("             • Automated isolated Ollama runtime and model provisioning.\n\n")
	fmt.Print("Choose mode [Press Enter for 1 (Remote), or type '2'/'local' for Local]: ")

	inputChan := make(chan string, 1)
	go func() {
		reader := bufio.NewReader(os.Stdin)
		text, _ := reader.ReadString('\n')
		inputChan <- strings.TrimSpace(text)
	}()

	chosenMode := "remote"
	select {
	case input := <-inputChan:
		lower := strings.ToLower(input)
		if lower == "2" || lower == "local" || lower == "l" {
			chosenMode = "local"
			fmt.Println("--> Selected: LOCAL Mode (Isolated Ollama Daemon)")
		} else {
			chosenMode = "remote"
			fmt.Println("--> Selected: REMOTE Mode (Default)")
		}
	case <-time.After(12 * time.Second):
		fmt.Println("\n--> No input received within 12s. Defaulting to REMOTE Mode.")
		chosenMode = "remote"
	}
	fmt.Printf("========================================================================\n\n")

	saveConfig(&AppConfig{
		Mode:         chosenMode,
		ConfiguredAt: time.Now(),
		TotalRAMGB:   ramGB,
	})
	return chosenMode
}
