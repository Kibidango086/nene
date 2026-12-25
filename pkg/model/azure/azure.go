package azure

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/nene-agent/nene/pkg/model"
	"github.com/nene-agent/nene/pkg/model/openai"
)

type Config struct {
	APIKey     string
	BaseURL    string
	APIVersion string
	Deployment string
	Model      string
	Timeout    time.Duration
	MaxTokens  int
}

// Provider talks to Azure OpenAI using the OpenAI-compatible chat completions
// wire format with an Azure endpoint URL and api-key header.
type Provider struct {
	config Config
	inner  *openai.Provider
}

func NewProvider(config Config) *Provider {
	if config.APIVersion == "" {
		config.APIVersion = "2024-10-21"
	}
	if config.Deployment == "" {
		config.Deployment = config.Model
	}
	baseURL := strings.TrimSuffix(config.BaseURL, "/")

	inner := openai.NewProvider(openai.Config{
		APIKey:    config.APIKey,
		BaseURL:   baseURL,
		Model:     config.Model,
		Timeout:   config.Timeout,
		MaxTokens: config.MaxTokens,
		Endpoint: func(string) string {
			return fmt.Sprintf("%s/openai/deployments/%s/chat/completions?api-version=%s",
				baseURL, config.Deployment, config.APIVersion)
		},
		Auth: func(req *http.Request) {
			if config.APIKey != "" {
				req.Header.Set("api-key", config.APIKey)
			}
		},
	})

	return &Provider{config: config, inner: inner}
}

func (p *Provider) Send(ctx context.Context, req *model.Request) (*model.Response, error) {
	if req.Model == "" {
		req.Model = p.config.Model
	}
	return p.inner.Send(ctx, req)
}

func (p *Provider) SendStream(ctx context.Context, req *model.Request) (<-chan *model.ResponseEvent, error) {
	if req.Model == "" {
		req.Model = p.config.Model
	}
	return p.inner.SendStream(ctx, req)
}
