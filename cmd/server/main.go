package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"flag"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	phcrypto "github.com/phantom-c2/phantom/internal/crypto"
	"github.com/phantom-c2/phantom/internal/server"
	"github.com/phantom-c2/phantom/internal/webui"
)

func findProjectRoot() string {
	dir, _ := os.Getwd()
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "."
}

const phantomVersion = "1.0.2"

func main() {
	configPath := flag.String("config", "configs/server.yaml", "Path to server configuration file")
	mode := flag.String("mode", "web", "Interface mode (Web UI only; cli/both are accepted for compatibility and fall back to web)")
	webAddr := flag.String("web-addr", "127.0.0.1:3000", "Web UI bind address")
	webTLSCert := flag.String("web-tls-cert", "", "TLS certificate file for the Web UI (enables HTTPS)")
	webTLSKey := flag.String("web-tls-key", "", "TLS private key file for the Web UI")
	webTLSSelfSigned := flag.Bool("web-tls-selfsigned", false, "Serve the Web UI over HTTPS with an auto-generated self-signed certificate")
	headless := flag.Bool("headless", false, "Compatibility flag; startup is always non-interactive")
	runDoctor := flag.Bool("doctor", false, "Run diagnostics and troubleshooting checks")
	showVersion := flag.Bool("version", false, "Show version and exit")
	flag.Parse()
	_ = *headless

	if *showVersion {
		fmt.Printf("Phantom C2 v%s (%s/%s, %s)\n", phantomVersion, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return
	}

	if *runDoctor {
		runDoctorChecks(*configPath)
		return
	}

	fmt.Printf("\n  Phantom C2 v%s — Web UI\n\n", phantomVersion)

	if (*webTLSCert == "") != (*webTLSKey == "") {
		fmt.Fprintln(os.Stderr, "[-] --web-tls-cert and --web-tls-key must be provided together")
		os.Exit(1)
	}
	if *webTLSSelfSigned && (*webTLSCert != "" || *webTLSKey != "") {
		fmt.Fprintln(os.Stderr, "[-] use either --web-tls-selfsigned or --web-tls-cert/--web-tls-key")
		os.Exit(1)
	}

	tlsCert, tlsKey := *webTLSCert, *webTLSKey
	if *webTLSSelfSigned {
		certFile, keyFile, dir, err := generateSelfSignedCert(*webAddr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[-] failed to generate self-signed certificate: %v\n", err)
			os.Exit(1)
		}
		tlsCert, tlsKey = certFile, keyFile
		defer os.RemoveAll(dir)
		fmt.Println("[*] Generated self-signed TLS certificate for the Web UI")
	}

	webScheme := "http"
	if tlsCert != "" && tlsKey != "" {
		webScheme = "https"
	}

	selectedMode := strings.ToLower(strings.TrimSpace(*mode))
	switch selectedMode {
	case "", "web", "2":
	case "cli", "1", "both", "3":
		fmt.Println("[!] CLI mode has been removed — Phantom is Web UI only; starting the Web UI")
	default:
		fmt.Fprintf(os.Stderr, "[-] Unknown mode: %s (Web UI is the only interface)\n", *mode)
		os.Exit(1)
	}

	// Load configuration
	fmt.Printf("[*] Loading configuration from %s\n", *configPath)
	cfg, err := server.LoadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[-] Failed to load config: %v\n", err)
		fmt.Println("    Run 'make keygen' first to generate RSA keys")
		os.Exit(1)
	}

	// Initialize server
	fmt.Println("[*] Initializing server...")
	srv, err := server.New(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[-] Failed to initialize server: %v\n", err)
		os.Exit(1)
	}

	// Setup listeners from config
	fmt.Println("[*] Setting up listeners...")
	if err := srv.SetupListeners(); err != nil {
		fmt.Fprintf(os.Stderr, "[-] Failed to setup listeners: %v\n", err)
		os.Exit(1)
	}

	// Auto-start HTTP listeners
	for _, lc := range cfg.Listeners {
		if lc.Type == "http" {
			if err := srv.StartListener(lc.Name); err != nil {
				fmt.Printf("[!] Could not auto-start listener %s: %v\n", lc.Name, err)
			} else {
				fmt.Printf("[+] Listener '%s' started on %s (%s)\n", lc.Name, lc.Bind, lc.Type)
			}
		}
	}

	// Auto-build agent binaries if they don't exist
	agentDir := "build/agents"
	os.MkdirAll(agentDir, 0755)

	// Determine listener URL for auto-built agents
	// Check PHANTOM_CALLBACK env var first, then derive from listener config
	agentCallbackURL := os.Getenv("PHANTOM_CALLBACK")
	if agentCallbackURL == "" {
		for _, lc := range cfg.Listeners {
			scheme := "https"
			if lc.Type == "http" {
				scheme = "http"
			}
			_, p, err := net.SplitHostPort(lc.Bind)
			if err != nil {
				if scheme == "https" {
					p = "443"
				} else {
					p = "80"
				}
			}
			port := ":" + p

			// Try to find the best routable IP
			host := "127.0.0.1"
			if addrs, err := net.InterfaceAddrs(); err == nil {
				for _, addr := range addrs {
					if ipnet, ok := addr.(*net.IPNet); ok && !ipnet.IP.IsLoopback() && ipnet.IP.To4() != nil {
						ip := ipnet.IP.String()
						// Skip Docker/WSL internal bridges
						if !strings.HasPrefix(ip, "10.255.") && !strings.HasPrefix(ip, "169.254.") {
							host = ip
							break
						}
					}
				}
			}
			agentCallbackURL = fmt.Sprintf("%s://%s%s", scheme, host, port)
			break
		}
	}

	// Get RSA public key for embedding
	module := "github.com/phantom-c2/phantom/internal/implant"
	ldflags := fmt.Sprintf("-s -w -X '%s.ListenerURL=%s' -X '%s.SleepSeconds=5' -X '%s.JitterPercent=20'", module, agentCallbackURL, module, module)
	if srv.PubKey != nil {
		keyBytes, err := phcrypto.PublicKeyToBytes(srv.PubKey)
		if err == nil {
			b64Key := base64.StdEncoding.EncodeToString(keyBytes)
			ldflags += fmt.Sprintf(" -X '%s.ServerPubKey=%s'", module, b64Key)
		}
	}

	for _, target := range []struct{ goos, suffix string }{
		{"linux", "phantom-agent_linux_amd64"},
		{"windows", "phantom-agent_windows_amd64.exe"},
	} {
		agentPath := agentDir + "/" + target.suffix
		if _, err := os.Stat(agentPath); err != nil {
			fmt.Printf("[*] Auto-building %s agent...\n", target.goos)
			buildCmd := exec.Command("go", "build", "-ldflags", ldflags, "-o", agentPath, "./cmd/agent")
			buildCmd.Dir = findProjectRoot()
			buildCmd.Env = append(os.Environ(), "GOOS="+target.goos, "GOARCH=amd64", "CGO_ENABLED=0")
			if out, err := buildCmd.CombinedOutput(); err != nil {
				fmt.Printf("[!] Auto-build %s failed: %s\n", target.goos, strings.TrimSpace(string(out)))
			} else {
				fmt.Printf("[+] Auto-built %s agent: %s\n", target.goos, agentPath)
			}
		}
	}

	// Start Web UI
	fmt.Printf("[+] Agent callback URL: %s\n", agentCallbackURL)
	ui := webui.New(srv, *webAddr)
	if webScheme == "https" {
		ui.SetTLS(tlsCert, tlsKey)
	}
	go func() {
		if err := ui.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "[-] Web UI error: %v\n", err)
			os.Exit(1)
		}
	}()

	fmt.Printf("[+] Web UI ready at %s://%s\n", webScheme, *webAddr)
	fmt.Println("[*] Press Ctrl+C to stop")

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	fmt.Println("\n[*] Shutting down...")
	srv.Shutdown()
}

// generateSelfSignedCert creates a temporary self-signed certificate for the
// Web UI bind address. Returns cert path, key path, and the temp directory.
func generateSelfSignedCert(bindAddr string) (string, string, string, error) {
	host, _, err := net.SplitHostPort(bindAddr)
	if err != nil {
		host = bindAddr
	}
	host = strings.Trim(host, "[]")
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", "", err
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", "", err
	}

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "Phantom C2 Web UI"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
	} else if host != "localhost" {
		tmpl.DNSNames = append(tmpl.DNSNames, host)
	}
	if hn, err := os.Hostname(); err == nil && hn != "" {
		tmpl.DNSNames = append(tmpl.DNSNames, hn)
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return "", "", "", err
	}

	dir, err := os.MkdirTemp("", "phantom-webui-tls-*")
	if err != nil {
		return "", "", "", err
	}
	certFile := filepath.Join(dir, "webui.crt")
	keyFile := filepath.Join(dir, "webui.key")

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certFile, certPEM, 0600); err != nil {
		os.RemoveAll(dir)
		return "", "", "", err
	}
	if err := os.WriteFile(keyFile, keyPEM, 0600); err != nil {
		os.RemoveAll(dir)
		return "", "", "", err
	}
	return certFile, keyFile, dir, nil
}

// runDoctorChecks performs non-destructive configuration/environment checks.
func runDoctorChecks(configPath string) {
	fmt.Printf("\n  Phantom C2 — Diagnostics (v%s, %s/%s)\n\n", phantomVersion, runtime.GOOS, runtime.GOARCH)
	failed := 0
	report := func(ok bool, name, detail string) {
		mark := "[+]"
		if !ok {
			mark = "[-]"
			failed++
		}
		fmt.Printf("  %s %-22s %s\n", mark, name, detail)
	}

	cfg, err := server.LoadConfig(configPath)
	if err != nil {
		report(false, "Server config", fmt.Sprintf("%s — %v", configPath, err))
		fmt.Printf("\n  %d check(s) failed\n", failed)
		os.Exit(1)
	}
	report(true, "Server config", configPath)

	for name, path := range map[string]string{
		"RSA private key": cfg.Server.RSAPrivateKey,
		"RSA public key":  cfg.Server.RSAPublicKey,
	} {
		if _, err := os.Stat(path); err == nil {
			report(true, name, path)
		} else {
			report(false, name, path+" — NOT FOUND (run 'make keygen')")
		}
	}

	if _, err := os.Stat(cfg.Server.Database); err == nil {
		report(true, "Database", cfg.Server.Database)
	} else {
		report(true, "Database", cfg.Server.Database+" (will be created)")
	}

	if _, err := os.Stat(filepath.Join("configs", "profiles", "default.yaml")); err == nil {
		report(true, "Default profile", "configs/profiles/default.yaml")
	} else {
		report(false, "Default profile", "configs/profiles/default.yaml — NOT FOUND")
	}

	report(len(cfg.Listeners) > 0, "Listeners", fmt.Sprintf("%d configured", len(cfg.Listeners)))

	if failed > 0 {
		fmt.Printf("\n  %d check(s) failed\n", failed)
		os.Exit(1)
	}
	fmt.Println("\n  All checks passed")
}
