package server

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/phantom-c2/phantom/internal/agent"
	cryptopkg "github.com/phantom-c2/phantom/internal/crypto"
	"github.com/phantom-c2/phantom/internal/db"
	"github.com/phantom-c2/phantom/internal/exchannel"
	"github.com/phantom-c2/phantom/internal/listener"
	"github.com/phantom-c2/phantom/internal/task"
)

// Server is the core Phantom C2 server.
type Server struct {
	Config      *Config
	DB          *db.Database
	PrivKey     *rsa.PrivateKey
	PubKey      *rsa.PublicKey
	AgentMgr    *agent.Manager
	TaskDisp    *task.Dispatcher
	ListenerMgr *listener.Manager
	TunnelMgr   *TunnelManager
	PluginMgr   *PluginManager
	ExChannels  *exchannel.Registry
	EventLog    []string
	OnEvent     func(string, ...interface{})
	Webhook     *WebhookNotifier
}

// New creates and initializes a new Phantom server.
func New(cfg *Config) (*Server, error) {
	// Open database
	database, err := db.Open(cfg.Server.Database)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	// Load RSA keys
	privKey, err := cryptopkg.LoadPrivateKey(cfg.Server.RSAPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("load private key: %w", err)
	}
	pubKey, err := cryptopkg.LoadPublicKey(cfg.Server.RSAPublicKey)
	if err != nil {
		return nil, fmt.Errorf("load public key: %w", err)
	}

	s := &Server{
		Config:      cfg,
		DB:          database,
		PrivKey:     privKey,
		PubKey:      pubKey,
		AgentMgr:    agent.NewManager(database, cfg.Server.DefaultSleep, cfg.Server.DefaultJitter),
		TaskDisp:    task.NewDispatcher(database),
		ListenerMgr: listener.NewManager(),
		TunnelMgr:   NewTunnelManager(),
		PluginMgr:   NewPluginManager("plugins"),
		ExChannels:  exchannel.NewRegistry(),
	}

	s.Webhook = LoadWebhook()

	// Encrypt persisted agent session keys with a key derived from the server
	// RSA private key, and restore sessions so agents survive server restarts.
	wrapDigest := sha256.Sum256(x509.MarshalPKCS1PrivateKey(privKey))
	if err := s.AgentMgr.EnableSessionPersistence(wrapDigest[:]); err != nil {
		return nil, fmt.Errorf("restore agent sessions: %w", err)
	}

	return s, nil
}

// SetupListeners creates listeners from configuration.
func (s *Server) SetupListeners() error {
	for _, lc := range s.Config.Listeners {
		// Load profile
		profilePath := filepath.Join("configs", "profiles", lc.Profile+".yaml")
		profile, err := listener.LoadProfile(profilePath)
		if err != nil {
			profile = listener.DefaultProfile()
		}

		cfg := listener.ListenerConfig{
			ID:           uuid.New().String(),
			Name:         lc.Name,
			Type:         lc.Type,
			BindAddr:     lc.Bind,
			Profile:      profile,
			TLSCert:      lc.TLSCert,
			TLSKey:       lc.TLSKey,
			PrivKey:      s.PrivKey,
			AgentMgr:     s.AgentMgr,
			TaskDisp:     s.TaskDisp,
			OnEvent:      s.handleEvent,
			Database:     s.DB,
			StagingToken: s.Config.Server.StagingToken,
		}

		var l listener.Listener
		switch lc.Type {
		case "ws", "wss":
			l = listener.NewWSListener(cfg)
		default:
			l = listener.NewHTTPListener(cfg)
		}

		if err := s.ListenerMgr.Add(l); err != nil {
			return err
		}

		// Save to DB
		s.DB.InsertListener(&db.ListenerRecord{
			ID:        l.GetID(),
			Name:      l.GetName(),
			Type:      l.GetType(),
			BindAddr:  l.GetBindAddr(),
			ProfileID: lc.Profile,
			TLSCert:   lc.TLSCert,
			TLSKey:    lc.TLSKey,
			Status:    "stopped",
		})
	}
	return nil
}

// StartListener starts a listener by name.
func (s *Server) StartListener(name string) error {
	err := s.ListenerMgr.Start(name)
	if err == nil {
		if l, ok := s.ListenerMgr.Get(name); ok {
			s.DB.UpdateListenerStatus(l.GetID(), "running")
		}
	}
	return err
}

// StopListener stops a listener by name.
func (s *Server) StopListener(name string) error {
	err := s.ListenerMgr.Stop(name)
	if err == nil {
		if l, ok := s.ListenerMgr.Get(name); ok {
			s.DB.UpdateListenerStatus(l.GetID(), "stopped")
		}
	}
	return err
}

// CreateListener creates and registers a new listener at runtime.
// Supported types: http, https, ws, wss, dns, tcp.
// SMB is agent-side only (use 'pivot start' on an agent).
func (s *Server) CreateListener(name, typ, bind, profile, tlsCert, tlsKey string) error {
	if typ == "smb" {
		return fmt.Errorf("SMB is not a server-side listener — deploy an agent then run: pivot start [pipe-name]")
	}

	prof := listener.DefaultProfile()
	if profile != "" && !strings.ContainsAny(profile, "/\\") && !strings.Contains(profile, "..") {
		profilePath := filepath.Join("configs", "profiles", profile+".yaml")
		if loaded, err := listener.LoadProfile(profilePath); err == nil {
			prof = loaded
		}
	}

	cfg := listener.ListenerConfig{
		ID:           uuid.New().String(),
		Name:         name,
		Type:         typ,
		BindAddr:     bind,
		Profile:      prof,
		TLSCert:      tlsCert,
		TLSKey:       tlsKey,
		PrivKey:      s.PrivKey,
		AgentMgr:     s.AgentMgr,
		TaskDisp:     s.TaskDisp,
		OnEvent:      s.handleEvent,
		Database:     s.DB,
		StagingToken: s.Config.Server.StagingToken,
	}

	var l listener.Listener
	switch typ {
	case "ws", "wss":
		l = listener.NewWSListener(cfg)
	default:
		l = listener.NewHTTPListener(cfg)
	}

	if err := s.ListenerMgr.Add(l); err != nil {
		return err
	}

	s.DB.InsertListener(&db.ListenerRecord{
		ID:        l.GetID(),
		Name:      l.GetName(),
		Type:      l.GetType(),
		BindAddr:  l.GetBindAddr(),
		ProfileID: profile,
		TLSCert:   tlsCert,
		TLSKey:    tlsKey,
		Status:    "stopped",
	})
	return nil
}

// Shutdown gracefully shuts down the server.
func (s *Server) Shutdown() {
	s.ListenerMgr.StopAll()
	s.DB.Close()
}

// RegisterExChannel registers a third-party External C2 channel.
// Call this before starting the server to add transport modules
// (Slack, Teams, GitHub Gists, DNS-over-HTTPS, etc.).
func (s *Server) RegisterExChannel(ch exchannel.Channel) {
	s.ExChannels.Register(ch)
}

// handleEvent processes events from listeners and other components.
// SetWebhook configures and persists the webhook notifier.
func (s *Server) SetWebhook(slackURL, discordURL string) error {
	if slackURL == "" && discordURL == "" {
		s.Webhook = nil
		return SaveWebhook("", "")
	}
	s.Webhook = NewWebhookNotifier(slackURL, discordURL)
	return SaveWebhook(slackURL, discordURL)
}

func (s *Server) handleEvent(event string, args ...interface{}) {
	msg := fmt.Sprintf("[%s]", event)
	for _, a := range args {
		msg += fmt.Sprintf(" %v", a)
	}
	s.EventLog = append(s.EventLog, msg)

	if s.OnEvent != nil {
		s.OnEvent(event, args...)
	}

	if s.Webhook != nil {
		switch event {
		case "agent_register":
			if len(args) >= 5 {
				s.Webhook.NotifyAgentRegistered(fmt.Sprint(args[0]), fmt.Sprint(args[1]), fmt.Sprint(args[2]), fmt.Sprint(args[3]), fmt.Sprint(args[4]))
			}
		case "listener_start":
			if len(args) >= 3 {
				s.Webhook.NotifyListenerEvent("start", fmt.Sprint(args[0]), fmt.Sprint(args[2]))
			}
		case "listener_stop":
			if len(args) >= 1 {
				s.Webhook.NotifyListenerEvent("stop", fmt.Sprint(args[0]), "")
			}
		}
	}
}
