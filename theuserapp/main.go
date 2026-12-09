package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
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
	"valluvapp/shared"
)

var (
	Version   = "1.0.0"
	BuiltAt   = "local-build"
	GoVersion = "unknown"
)

//go:embed dist/*
var distFS embed.FS

func main() {
	loadedEnvPath := ""
	envNames := []string{"local.env", "vappu.env"}
	if custom := strings.TrimSpace(os.Getenv("VAPP_LOCAL_ENV")); custom != "" {
		envNames = []string{custom}
	}
	for _, name := range envNames {
		if p, err := shared.LoadEnvFromFile(".", name, nil); err == nil {
			loadedEnvPath = p
			break
		}
	}
	registerOllamaFlags()

	uiPort := flag.String("uiPort", getEnv("VAPP_UI_PORT", "11080"), "Port for serving embedded user interface")
	aiPort := flag.String("aiPort", getEnv("VAPP_AI_PORT", DefaultOllamaPort), "Port for local Ollama daemon")
	serverURL := flag.String("serverUrl", getEnv("VAPP_SERVER_URL", "http://127.0.0.1:8000"), "Central server base URL")
	remote := flag.Bool("remote", false, "Force REMOTE mode (direct integration with backend agentmodule at serverUrl)")
	local := flag.Bool("local", false, "Force LOCAL mode (runs on-device Ollama model)")
	ollama := flag.Bool("ollama", getEnvBool("VAPP_OLLAMA", false), "Use ollama in local mode (env: VAPP_OLLAMA, default: false)")
	modelId := flag.String("modelId", getEnv("VAPP_MODEL_ID", getEnv("VAPP_LLM_MODEL", DefaultOllamaModel)), "Shared local Ollama model identifier (env: VAPP_MODEL_ID / VAPP_LLM_MODEL)")
	dataModelId := flag.String("dataModelId", "", "DataAgent local model identifier override (env: VAPP_DATA_LLM_MODEL)")
	olapModelId := flag.String("olapModelId", "", "AnalyticAgent local model identifier override (env: VAPP_OLAP_LLM_MODEL)")
	tenantsDir := flag.String("tenantsDir", "", "Custom folder for external per-tenant CSS overrides (auto-discovers tenants/<mnemonic>/theme.css)")
	tlsCaFile := flag.String("tlsCaFile", getEnv("VAPP_TLS_CA_FILE", ""), "Optional CA PEM file for trusting self-signed central server certificates (env: VAPP_TLS_CA_FILE)")
	tlsCertFile := flag.String("tlsCertFile", getEnv("VAPP_TLS_CLIENT_CERT_FILE", ""), "Optional client certificate PEM for mTLS to central server (env: VAPP_TLS_CLIENT_CERT_FILE)")
	tlsKeyFile := flag.String("tlsKeyFile", getEnv("VAPP_TLS_CLIENT_KEY_FILE", ""), "Optional client private key PEM for mTLS to central server (env: VAPP_TLS_CLIENT_KEY_FILE)")

	flag.Usage = func() {
		fmt.Printf("ValluvApp Desktop Host (vappu v%s)\n\n", Version)
		fmt.Printf("Usage: %s [flags]\n\n", filepath.Base(os.Args[0]))
		fmt.Println("Precedence: CLI flags > OS environment > .env file (local.env / vappu.env / VAPP_LOCAL_ENV via shared.LoadEnvFromFile)")
		fmt.Println("Flags:")
		fmt.Println("  -remote         Direct integration with backend agentmodule at serverUrl (default)")
		fmt.Println("  -local          Run DataAgent & AnalyticAgent locally via Ollama (requires 16GB+ RAM)")
		fmt.Println("  -ollama         Alias for -local (env: VAPP_OLLAMA, default: false)")
		fmt.Println("  -serverUrl      Central server URL (env: VAPP_SERVER_URL, default: http://127.0.0.1:8000)")
		fmt.Println("  -tlsCaFile      CA PEM file for self-signed HTTPS central server (env: VAPP_TLS_CA_FILE)")
		fmt.Println("  -tlsCertFile    Client certificate PEM for mTLS central server (env: VAPP_TLS_CLIENT_CERT_FILE)")
		fmt.Println("  -tlsKeyFile     Client private key PEM for mTLS central server (env: VAPP_TLS_CLIENT_KEY_FILE)")
		fmt.Println("  -uiPort         Port for embedded web UI (env: VAPP_UI_PORT, default: 11080)")
		fmt.Println("  -aiPort         Port for managed local Ollama daemon (env: VAPP_AI_PORT, default: 11180)")
		fmt.Println("  -modelId        Shared local model (env: VAPP_MODEL_ID / VAPP_LLM_MODEL, default: " + DefaultOllamaModel + ")")
		fmt.Println("  -dataModelId    DataAgent local model override (env: VAPP_DATA_LLM_MODEL)")
		fmt.Println("  -olapModelId    AnalyticAgent local model override (env: VAPP_OLAP_LLM_MODEL)")
		fmt.Println("  -tenantsDir     Custom directory for per-tenant CSS overrides (defaults to auto-discovery)")
		fmt.Println("  -ollamaMaxPulls Max concurrent Ollama model pulls (env: VAPP_OLLAMA_MAX_PULLS, default: 1)")
		fmt.Println("  -ollamaNumParallel Max parallel Ollama requests (env: VAPP_OLLAMA_NUM_PARALLEL, default: 1)")
		fmt.Println("  -ollamaMaxLoadedModels Max loaded Ollama models (env: VAPP_OLLAMA_MAX_LOADED_MODELS, default: 1)")
		fmt.Println("  -ollamaNoUpdate Disable Ollama update checks (env: VAPP_OLLAMA_NO_UPDATE, default: true)")
		fmt.Println("  -help, --help   Show this help message")
	}
	flag.Parse()

	upstreamTransport, tlsErr := buildUpstreamTransport(*tlsCaFile, *tlsCertFile, *tlsKeyFile)
	if tlsErr != nil {
		fmt.Fprintf(os.Stderr, "Fatal: invalid upstream TLS configuration: %v\n", tlsErr)
		os.Exit(1)
	}

	explicitFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		explicitFlags[f.Name] = true
	})

	if *ollama {
		*local = true
	}
	activeMode := resolveMode(*remote, *local, *serverURL)
	isRemote := (activeMode == "remote")

	sharedModel := normalizeOllamaModel(*modelId)
	dataModel := sharedModel
	if explicitFlags["dataModelId"] && strings.TrimSpace(*dataModelId) != "" {
		dataModel = normalizeOllamaModel(*dataModelId)
	} else if !explicitFlags["modelId"] {
		if envDataModel := strings.TrimSpace(os.Getenv("VAPP_DATA_LLM_MODEL")); envDataModel != "" {
			dataModel = normalizeOllamaModel(envDataModel)
		}
	}
	olapModel := sharedModel
	if explicitFlags["olapModelId"] && strings.TrimSpace(*olapModelId) != "" {
		olapModel = normalizeOllamaModel(*olapModelId)
	} else if !explicitFlags["modelId"] {
		if envOlapModel := strings.TrimSpace(os.Getenv("VAPP_OLAP_LLM_MODEL")); envOlapModel != "" {
			olapModel = normalizeOllamaModel(envOlapModel)
		}
	}

	modeName := "LOCAL (Ollama)"
	var err error
	var ollamaCmd *exec.Cmd
	var dataUpstreamURL string
	var olapUpstreamURL string

	if isRemote {
		modeName = fmt.Sprintf("REMOTE (Direct integration to %s)", *serverURL)
	} else {
		managedURL := "http://127.0.0.1:" + *aiPort
		sharedInferURL := strings.TrimRight(getEnv("VAPP_LOCAL_INFERENCE_URL", ""), "/")
		dataUpstreamURL = strings.TrimRight(getEnv("VAPP_DATA_LOCAL_INFERENCE_URL", sharedInferURL), "/")
		olapUpstreamURL = strings.TrimRight(getEnv("VAPP_OLAP_LOCAL_INFERENCE_URL", sharedInferURL), "/")

		var managedModels []string
		addManagedModel := func(m string) {
			for _, existing := range managedModels {
				if strings.EqualFold(existing, m) {
					return
				}
			}
			managedModels = append(managedModels, m)
		}
		if dataUpstreamURL == "" {
			dataUpstreamURL = managedURL
			addManagedModel(dataModel)
		}
		if olapUpstreamURL == "" {
			olapUpstreamURL = managedURL
			addManagedModel(olapModel)
		}

		for _, m := range managedModels {
			var cmd *exec.Cmd
			cmd, _, err = StartManagedOllamaServer(context.Background(), m, *aiPort)
			if err != nil {
				break
			}
			if ollamaCmd == nil && cmd != nil {
				ollamaCmd = cmd
			}
		}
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
	if loadedEnvPath != "" {
		fmt.Printf("⚙️  Env File        : %s\n", loadedEnvPath)
	}
	fmt.Printf("🤖 AI Engine Mode  : %s\n", modeName)
	fmt.Printf("🌐 Embedded Web UI : http://127.0.0.1:%s\n", *uiPort)
	fmt.Printf("🔗 Central Server  : %s\n", *serverURL)
	if strings.TrimSpace(*tlsCaFile) != "" || strings.TrimSpace(*tlsCertFile) != "" {
		fmt.Printf("🔒 Upstream TLS    : CA=%q mTLS=%t\n", strings.TrimSpace(*tlsCaFile), strings.TrimSpace(*tlsCertFile) != "")
	}
	if !isRemote {
		fmt.Printf("📦 DataAgent LLM   : %s -> %s\n", dataModel, dataUpstreamURL)
		fmt.Printf("📊 AnalyticAgent   : %s -> %s\n", olapModel, olapUpstreamURL)
	}
	tenantDirInfo := *tenantsDir
	if tenantDirInfo == "" {
		tenantDirInfo = os.Getenv("VAPP_TENANT_DIR")
	}
	if tenantDirInfo == "" {
		tenantDirInfo = "auto-discovery (tenants/<mnemonic>/theme.css, ./<mnemonic>/theme.css)"
	}
	fmt.Printf("🎨 Tenant Themes   : %s\n", tenantDirInfo)
	fmt.Printf("======================================================\n\n")

	uiServer := createUIServer(serverURL, uiPort, tenantsDir, upstreamTransport, activeMode, *aiPort, dataModel, olapModel, dataUpstreamURL, olapUpstreamURL)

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
			filepath.Join(cwd, "tenant", mnemonic, "theme.css"),
			filepath.Join(cwd, "..", "runtime", "tenants", mnemonic, "theme.css"),
			filepath.Join(cwd, "zexec", "runtime", "deployments", mnemonic, "theme.css"),
			filepath.Join(cwd, mnemonic, "theme.css"), // Direct local tenant repository/folder
		)
	}

	// 5. Relative to running executable
	if execPath, err := os.Executable(); err == nil {
		execDir := filepath.Dir(execPath)
		candidates = append(candidates,
			filepath.Join(execDir, "tenants", mnemonic, "theme.css"),
			filepath.Join(execDir, "..", "tenants", mnemonic, "theme.css"),
			filepath.Join(execDir, "..", "runtime", "tenants", mnemonic, "theme.css"),
			filepath.Join(execDir, "tenant", mnemonic, "theme.css"),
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

func newStripPrefixReverseProxy(prefix, rawTarget string) http.Handler {
	targetURL, err := url.Parse(rawTarget)
	if err != nil || targetURL.Scheme == "" || targetURL.Host == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "invalid local inference upstream URL", http.StatusBadGateway)
		})
	}
	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.FlushInterval = -1
	origDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		req.URL.Path = strings.TrimPrefix(req.URL.Path, prefix)
		if !strings.HasPrefix(req.URL.Path, "/") {
			req.URL.Path = "/" + req.URL.Path
		}
		if req.URL.RawPath != "" {
			req.URL.RawPath = strings.TrimPrefix(req.URL.RawPath, prefix)
			if !strings.HasPrefix(req.URL.RawPath, "/") {
				req.URL.RawPath = "/" + req.URL.RawPath
			}
		}
		origDirector(req)
		req.Host = targetURL.Host
	}
	return proxy
}

func buildUpstreamTransport(caFile, clientCertFile, clientKeyFile string) (http.RoundTripper, error) {
	caFile = strings.TrimSpace(caFile)
	clientCertFile = strings.TrimSpace(clientCertFile)
	clientKeyFile = strings.TrimSpace(clientKeyFile)

	if caFile == "" && clientCertFile == "" && clientKeyFile == "" {
		return nil, nil
	}
	if (clientCertFile != "") != (clientKeyFile != "") {
		return nil, fmt.Errorf("both -tlsCertFile (VAPP_TLS_CLIENT_CERT_FILE) and -tlsKeyFile (VAPP_TLS_CLIENT_KEY_FILE) must be set together")
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{
			tls.SecP384r1MLKEM1024,
			tls.X25519MLKEM768,
			tls.SecP256r1MLKEM768,
			tls.X25519,
			tls.CurveP384,
		},
	}
	if caFile != "" {
		caPEM, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("failed to read CA file %q: %w", caFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("no valid CA certificates found in %q", caFile)
		}
		tlsCfg.RootCAs = pool
	}
	if clientCertFile != "" && clientKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(clientCertFile, clientKeyFile)
		if err != nil {
			return nil, fmt.Errorf("failed to load client keypair: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = tlsCfg
	return tr, nil
}

func createUIServer(serverURL *string, uiPort *string, tenantsDir *string, upstreamTransport http.RoundTripper, activeMode string, aiPort string, dataModel string, olapModel string, dataUpstreamURL string, olapUpstreamURL string) *http.Server {
	subFS, err := fs.Sub(distFS, "dist/theapp")
	if err != nil {
		subFS, err = fs.Sub(distFS, "dist")
		if err != nil {
			log.Fatalf("Fatal: failed to load embedded UI filesystem: %v", err)
		}
	}

	uiMux := http.NewServeMux()

	// Report desktop host AI mode (-remote vs -local) and same-origin AI endpoints to embedded UI
	uiMux.HandleFunc("/local-ai/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		dataURL := ""
		olapURL := ""
		if activeMode == "local" {
			dataURL = "/local-ai/data"
			olapURL = "/local-ai/olap"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"online":     true,
			"mode":       activeMode,
			"ai_port":    aiPort,
			"model":      dataModel,
			"url":        dataURL,
			"data_model": dataModel,
			"data_url":   dataURL,
			"olap_model": olapModel,
			"olap_url":   olapURL,
		})
	})

	if activeMode == "local" {
		uiMux.Handle("/local-ai/data/", newStripPrefixReverseProxy("/local-ai/data", dataUpstreamURL))
		uiMux.Handle("/local-ai/olap/", newStripPrefixReverseProxy("/local-ai/olap", olapUpstreamURL))
	}

	// Reverse-proxy /api/ directly to the central server so frontend fetch('/api/...') works seamlessly
	if targetURL, err := url.Parse(*serverURL); err == nil {
		proxy := httputil.NewSingleHostReverseProxy(targetURL)
		proxy.FlushInterval = -1
		if upstreamTransport != nil {
			proxy.Transport = upstreamTransport
		}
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

		// Case 2: Direct tenant access (e.g. /demo or /demo/) -> redirect to /demo/theapp/
		if len(parts) == 1 {
			http.Redirect(w, r, fmt.Sprintf("/%s/theapp/", parts[0]), http.StatusFound)
			return
		}

		// Case 3: Valid tenant app route: /<mnemonic>/theapp/...
		if len(parts) >= 2 && parts[1] == "theapp" {
			subPath := strings.Join(parts[2:], "/")

			// If empty subpath (/demo/theapp/ or /demo/theapp) -> serve index.html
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
		http.Error(w, "Access Denied: Missing tenant mnemonic in URL path. Please access via /<mnemonic>/theapp/ (e.g. /demo/theapp/)", http.StatusBadRequest)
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
