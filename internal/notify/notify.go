// Package notify delivers workflow health reports to third-party channels:
// a generic JSON webhook, WeCom (企业微信) group robot and WeCom app messages.
// Delivery is best-effort: every channel has its own timeout, failures are
// logged and never propagated back to the workflow run.
package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"opsflow/internal/report"
)

// Config configures the notification service. A channel is active when its
// required fields are set.
type Config struct {
	Enabled       bool
	OnStatus      []string
	Timeout       time.Duration
	Webhook       WebhookConfig
	WeComGroupURL string
	WeComApp      WeComAppConfig
	WeComBaseURL  string // optional override for tests; defaults to the WeCom API host
	SMTP          SMTPConfig
}

// SMTPConfig configures the SMTP email channel.
type SMTPConfig struct {
	Host     string
	Port     int // defaults to 465; port 465 defaults to "ssl", other ports to "starttls"
	Username string
	Password string
	From     string // defaults to Username
	To       []string
	Security string // "ssl" (implicit TLS), "starttls" or "none" (local testing only)
}

// WebhookConfig configures the generic JSON webhook channel.
type WebhookConfig struct {
	URL    string
	Secret string
}

// WeComAppConfig configures the WeCom self-built app message channel.
type WeComAppConfig struct {
	CorpID     string
	CorpSecret string
	AgentID    int
	ToUser     string
	ToParty    string
	ToTag      string
}

// Channel sends one health report to one destination.
type Channel interface {
	Name() string
	Send(ctx context.Context, rep *report.Report) error
}

// Service fans a report out to all configured channels.
type Service struct {
	enabled  bool
	onStatus map[string]struct{}
	timeout  time.Duration
	channels []Channel
	logger   *slog.Logger
}

var _ report.Notifier = (*Service)(nil)

var allowedStatuses = map[string]struct{}{
	"SUCCESS":   {},
	"FAILED":    {},
	"CANCELLED": {},
}

// New creates a notification Service.
func New(cfg Config, logger *slog.Logger) (*Service, error) {
	if logger == nil {
		logger = slog.Default()
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	statuses, err := normalizeStatuses(cfg.OnStatus)
	if err != nil {
		return nil, err
	}

	client := &http.Client{}
	var channels []Channel

	if webhookURL := strings.TrimSpace(cfg.Webhook.URL); webhookURL != "" {
		channel, err := newWebhookChannel(webhookURL, cfg.Webhook.Secret, client)
		if err != nil {
			return nil, fmt.Errorf("notify webhook: %w", err)
		}
		channels = append(channels, channel)
	}
	if groupURL := strings.TrimSpace(cfg.WeComGroupURL); groupURL != "" {
		channel, err := newWeComGroupChannel(groupURL, client)
		if err != nil {
			return nil, fmt.Errorf("notify wecom group: %w", err)
		}
		channels = append(channels, channel)
	}
	appCfg := cfg.WeComApp
	appCfg.CorpID = strings.TrimSpace(appCfg.CorpID)
	appCfg.CorpSecret = strings.TrimSpace(appCfg.CorpSecret)
	appCfg.ToUser = strings.TrimSpace(appCfg.ToUser)
	appCfg.ToParty = strings.TrimSpace(appCfg.ToParty)
	appCfg.ToTag = strings.TrimSpace(appCfg.ToTag)
	appConfigured := appCfg.CorpID != "" || appCfg.CorpSecret != "" || appCfg.AgentID > 0 ||
		appCfg.ToUser != "" || appCfg.ToParty != "" || appCfg.ToTag != ""
	if appConfigured {
		channel, err := newWeComAppChannel(appCfg, cfg.WeComBaseURL, client)
		if err != nil {
			return nil, fmt.Errorf("notify wecom app: %w", err)
		}
		channels = append(channels, channel)
	}
	if smtpConfigured(cfg.SMTP) {
		channel, err := newSMTPChannel(cfg.SMTP, nil)
		if err != nil {
			return nil, fmt.Errorf("notify smtp: %w", err)
		}
		channels = append(channels, channel)
	}

	if cfg.Enabled && len(channels) == 0 {
		return nil, errors.New("notify is enabled but no channel is configured")
	}
	return &Service{
		enabled:  cfg.Enabled,
		onStatus: statuses,
		timeout:  timeout,
		channels: channels,
		logger:   logger,
	}, nil
}

// Notify sends the report to every configured channel when notifications are
// enabled and the run status matches on_status. Channel failures are logged and
// do not prevent other channels from being attempted.
func (s *Service) Notify(ctx context.Context, rep *report.Report) {
	if s == nil || !s.enabled || rep == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := s.onStatus[strings.ToUpper(strings.TrimSpace(rep.RunStatus))]; !ok {
		return
	}
	for _, channel := range s.channels {
		channelCtx, cancel := context.WithTimeout(ctx, s.timeout)
		err := channel.Send(channelCtx, rep)
		cancel()
		if err != nil {
			s.logger.Error("send health report notification failed",
				"channel", channel.Name(),
				"run_id", rep.RunID,
				"workflow_id", rep.WorkflowID,
				"result", rep.Result,
				"error", err,
			)
			continue
		}
		s.logger.Info("health report notification sent",
			"channel", channel.Name(),
			"run_id", rep.RunID,
			"workflow_id", rep.WorkflowID,
			"result", rep.Result,
		)
	}
}

func normalizeStatuses(values []string) (map[string]struct{}, error) {
	result := make(map[string]struct{}, len(values))
	for _, raw := range values {
		status := strings.ToUpper(strings.TrimSpace(raw))
		if status == "" {
			return nil, errors.New("notify.on_status must not contain empty values")
		}
		if _, ok := allowedStatuses[status]; !ok {
			return nil, fmt.Errorf("notify.on_status %q is not supported", raw)
		}
		result[status] = struct{}{}
	}
	if len(result) == 0 {
		result["SUCCESS"] = struct{}{}
		result["FAILED"] = struct{}{}
	}
	return result, nil
}

func validateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("URL must be an absolute http(s) URL")
	}
	return nil
}
