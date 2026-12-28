// Copyright (C) 2017-2026 The Rune Authors
// SPDX-License-Identifier: GPL-3.0-or-later
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or (at
// your option) any later version.
//
// This program is distributed in the hope that it will be useful, but
// WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU
// General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

package llmrouter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/ide/idepkg/idepkgtest"
	"unstable.build/rune/internal/llm"
	"unstable.build/rune/internal/llm/bedrock"
	"unstable.build/rune/internal/llm/codex"
	"unstable.build/rune/internal/llm/gemini"
	"unstable.build/rune/internal/llm/llamacpp"
	"unstable.build/rune/internal/llm/llamacpp/ociregistry"
	"unstable.build/rune/internal/llm/llmsearch"
	"unstable.build/rune/internal/llm/openai"
	"unstable.build/rune/internal/workspace"
)

func TestMain(m *testing.M) {
	absent := filepath.Join(os.TempDir(), "rune-llmrouter-absent-aws-config")
	for k, v := range map[string]string{
		"AWS_REGION":                  "",
		"AWS_DEFAULT_REGION":          "",
		"AWS_PROFILE":                 "",
		"AWS_CONFIG_FILE":             absent,
		"AWS_SHARED_CREDENTIALS_FILE": absent,
		"AWS_EC2_METADATA_DISABLED":   "true",
	} {
		if v == "" {
			_ = os.Unsetenv(k)
			continue
		}
		_ = os.Setenv(k, v)
	}
	os.Exit(m.Run())
}

const searchModel = "huggingface.co/ggml-org/embeddinggemma-2-GGUF:Q8_0"

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func newSearchService(t *testing.T, reg *llamacpp.Registry, closer closerFunc) *llmsearch.Service {
	t.Helper()
	return llmsearch.New(
		llmsearch.Config{Enabled: true, Model: searchModel, Options: llmsearch.DefaultOptions()},
		llmsearch.NewFakeEmbedderFactory(), reg, closer)
}

// newRouter builds a router over an empty model registry, with a search
// service that embeds searchModel with the fake embedder.
func newRouter(t *testing.T, cfg llm.Config, storage storageapi.Service, local llmapi.Service) *Router {
	t.Helper()
	reg, err := llamacpp.NewRegistry(t.TempDir())
	require.NoError(t, err)
	return New(cfg, reg, storage, local, newSearchService(t, reg, func() error { return nil }))
}

// seedLocalModel writes a manifest and a weight blob for name, as a
// download would.
func seedLocalModel(t *testing.T, reg *llamacpp.Registry, name string) {
	t.Helper()
	ref, err := llamacpp.ParseReference(name)
	require.NoError(t, err)
	body := []byte("gguf " + name)
	sum := sha256.Sum256(body)
	blobs := filepath.Join(reg.Root(), "blobs")
	require.NoError(t, os.MkdirAll(blobs, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(blobs, "sha256-"+hex.EncodeToString(sum[:])), body, 0o644))
	manifest, err := json.Marshal(ociregistry.Manifest{
		SchemaVersion: 2,
		MediaType:     ociregistry.MediaTypeDockerManifestV2,
		Layers: []ociregistry.Descriptor{{
			MediaType: ociregistry.MediaTypeOllamaModel,
			Digest:    "sha256:" + hex.EncodeToString(sum[:]),
			Size:      int64(len(body)),
		}},
	})
	require.NoError(t, err)
	dir := filepath.Join(reg.Root(), "manifests", ref.Host, filepath.FromSlash(ref.Repository))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ref.Tag), manifest, 0o644))
}

// openSearchIndex opens r's index of a workspace holding two Go files and
// waits for it to be built.
func openSearchIndex(t *testing.T, r *Router) (workspaceapi.URI, *idepkgtest.Notifications) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"billing/invoice.go": "package billing\n\n// InvoiceTotal sums the invoice lines and the sales tax.\nfunc InvoiceTotal() {}\n",
		"geo/route.go":       "package geo\n\n// ShortestRoute walks the map between two cities.\nfunc ShortestRoute() {}\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	root, err := workspaceapi.CurrentUserHostURI(dir)
	require.NoError(t, err)
	fsys, err := workspace.NewFileScheme(context.Background(), config.NopConfig(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fsys.Close() })
	notify := idepkgtest.NewNotifications(t)
	idx, err := r.SearchService().OpenIndex(llmsearch.IndexConfig{
		Root:     root,
		FS:       fsys,
		DB:       storagestub.NewInMemoryService(),
		Notify:   notify,
		Schedule: func(fn func()) bool { fn(); return true },
		Options:  llmsearch.DefaultOptions(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, idx.Wait(ctx))
	return root, notify
}

// newTestRouter constructs a router with sensible defaults.
func newTestRouter(t *testing.T) *Router {
	t.Helper()
	cfg := llm.DefaultConfig()
	// Pin the Gemini client at a closed loopback endpoint with a dummy key so
	// the live model listing fails instantly without reaching Google, keeping
	// catalog tests hermetic regardless of GOOGLE_API_KEY/GEMINI_API_KEY in
	// the environment.
	cfg.Gemini.APIKey = "test-key"
	cfg.Gemini.BaseURL = "http://127.0.0.1:1"
	return newRouter(t, cfg, storagestub.NewInMemoryService(), &fakeLocalService{})
}

// newTestRouterWithLocal is newTestRouter but also returns the injected
// local backend so tests can assert delegation and Close behaviour.
func newTestRouterWithLocal(t *testing.T) (*Router, *fakeLocalService) {
	t.Helper()
	cfg := llm.DefaultConfig()
	cfg.Gemini.APIKey = "test-key"
	cfg.Gemini.BaseURL = "http://127.0.0.1:1"
	local := &fakeLocalService{}
	r := newRouter(t, cfg, storagestub.NewInMemoryService(), local)
	return r, local
}

func TestNew_ConstructsLocalRegistry(t *testing.T) {
	r := newTestRouter(t)
	require.NotNil(t, r.LocalRegistry())
}

func TestRouter_CanGenerateImages(t *testing.T) {
	for _, tc := range []struct {
		name      string
		provider  string
		cred      *codex.Credential
		available bool
		err       string
	}{
		{name: "missing", provider: ProviderCodex, err: "no codex credential"},
		{name: "free", provider: ProviderCodex, cred: &codex.Credential{AccessToken: "token", PlanType: "free"}, available: true},
		{name: "paid", provider: ProviderCodex, cred: &codex.Credential{AccessToken: "token", PlanType: "plus"}, available: true},
		{name: "unspecified plan", provider: ProviderCodex, cred: &codex.Credential{AccessToken: "token"}, available: true},
		{name: "openai", provider: ProviderOpenAI, available: true},
		{name: "anthropic", provider: ProviderAnthropic},
		{name: "ollama", provider: ProviderOllama},
		{name: "empty provider", err: "ModelEntry.Provider must be set"},
		{name: "unknown provider", provider: "unknown", err: "no provider registered"},
		{name: "invalid token", provider: ProviderCodex, cred: &codex.Credential{PlanType: "plus"}, err: "missing access token"},
		{name: "expired", provider: ProviderCodex, cred: &codex.Credential{AccessToken: "token", PlanType: "plus", Expiry: time.Now().Add(-time.Hour)}, err: "expired and has no refresh token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRouter(t)
			r.cfg.OpenAI.APIKey = "openai-token"
			r.cfg.Anthropic.APIKey = "anthropic-token"
			ctx := context.Background()
			if tc.cred != nil {
				require.NoError(t, codex.SaveCredential(ctx, r.storage, *tc.cred))
			}
			model := llmapi.ModelEntry{Provider: tc.provider}
			available, err := r.CanGenerateImages(ctx, model)
			assert.Equal(t, tc.available, available)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			if !tc.available {
				image, err := r.GenerateImage(ctx, model, llmapi.ImageRequest{Prompt: "a tree"})
				require.Error(t, err)
				assert.Empty(t, image)
				if tc.err != "" {
					assert.ErrorContains(t, err, tc.err)
				}
			}
		})
	}
}

func TestRouter_GenerateImage_ResolvesCurrentCredentials(t *testing.T) {
	r := newTestRouter(t)
	ctx := context.Background()
	model := llmapi.ModelEntry{Provider: ProviderCodex}
	cred := codex.Credential{AccessToken: "token", PlanType: "plus"}
	require.NoError(t, codex.SaveCredential(ctx, r.storage, cred))
	available, err := r.CanGenerateImages(ctx, model)
	require.NoError(t, err)
	require.True(t, available)
	cred.AccessToken = ""
	require.NoError(t, codex.SaveCredential(ctx, r.storage, cred))
	_, err = r.GenerateImage(ctx, model, llmapi.ImageRequest{Prompt: "a tree"})
	require.ErrorContains(t, err, "missing access token")
}

func TestRouter_ImageGeneration_Closed(t *testing.T) {
	r := newTestRouter(t)
	require.NoError(t, r.Close())
	for _, provider := range []string{ProviderCodex, ProviderOpenAI} {
		model := llmapi.ModelEntry{Provider: provider}
		available, err := r.CanGenerateImages(context.Background(), model)
		assert.False(t, available)
		require.ErrorIs(t, err, ErrRouterClosed)
		image, err := r.GenerateImage(context.Background(), model, llmapi.ImageRequest{})
		assert.Empty(t, image)
		require.ErrorIs(t, err, ErrRouterClosed)
	}
}

// TestRouter_CreateCompletionEffortReachesProvider checks the effort the
// OpenAI API is sent: the request's, else the alias's, else high.
func TestRouter_CreateCompletionEffortReachesProvider(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		assert.NoError(t, json.NewDecoder(req.Body).Decode(&body))
		mu.Lock()
		sent = append(sent, body.Reasoning.Effort)
		mu.Unlock()
		http.Error(w, "no completions here", http.StatusBadRequest)
	}))
	defer server.Close()
	gpt := "openai/" + openai.GPT5Dot5
	tests := []struct {
		name     string
		setup    func(t *testing.T, r *Router)
		model    llmapi.ModelEntry
		explicit llmapi.ReasoningEffort
		want     string
	}{
		{
			name:  "the alias's effort",
			setup: setAlias(llmapi.DefaultModel, gpt, llmapi.ReasoningEffortLow),
			model: llmapi.ModelEntry{Name: llmapi.DefaultModel},
			want:  "low",
		},
		{
			name:     "the request's effort beats the alias's",
			setup:    setAlias(llmapi.DefaultModel, gpt, llmapi.ReasoningEffortLow),
			model:    llmapi.ModelEntry{Name: llmapi.DefaultModel},
			explicit: llmapi.ReasoningEffortMedium,
			want:     "medium",
		},
		{
			name:  "an alias without effort runs at high",
			setup: setAlias(llmapi.DefaultModel, gpt, ""),
			model: llmapi.ModelEntry{Name: llmapi.DefaultModel},
			want:  "high",
		},
		{
			name:  "an unset reserved alias runs at the effort of default",
			setup: setAlias(llmapi.DefaultModel, gpt, llmapi.ReasoningEffortLow),
			model: llmapi.ModelEntry{Name: "compact"},
			want:  "low",
		},
		{
			name:  "a model resolved from an alias keeps its effort",
			setup: setAlias(llmapi.DefaultModel, gpt, llmapi.ReasoningEffortLow),
			model: llmapi.ModelEntry{
				Provider: ProviderOpenAI, Name: openai.GPT5Dot5, ContextWindow: 400_000,
				ReasoningEffort: llmapi.ReasoningEffortLow,
			},
			want: "low",
		},
		{
			name:  "a model named without an alias runs at high",
			setup: func(*testing.T, *Router) {},
			model: llmapi.ModelEntry{Provider: ProviderOpenAI, Name: openai.GPT5Dot5, ContextWindow: 400_000},
			want:  "high",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mu.Lock()
			sent = nil
			mu.Unlock()
			r := newTestRouter(t)
			r.cfg.OpenAI.BaseURL = server.URL
			r.cfg.OpenAI.APIKey = "token"
			tt.setup(t, r)
			ctx := context.Background()
			it, err := r.CreateCompletion(ctx, tt.model, llmapi.Request{
				Messages:        []llmapi.Message{{Role: llmapi.RoleUser, Content: "hi"}},
				ReasoningEffort: tt.explicit,
			})
			require.NoError(t, err)
			for {
				if _, ok := it.Next(ctx); !ok {
					break
				}
			}
			_ = it.Close()
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, []string{tt.want}, sent)
		})
	}
}

func TestRouter_GenerateImage_ForwardsToConfiguredBaseURL(t *testing.T) {
	for _, provider := range []string{ProviderCodex, ProviderOpenAI} {
		t.Run(provider, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				assert.Equal(t, http.MethodPost, req.Method)
				assert.Equal(t, "Bearer image-token", req.Header.Get("Authorization"))
				assert.Equal(t, "/custom/images/generations", req.URL.Path)
				if provider == ProviderCodex {
					assert.Equal(t, "account", req.Header.Get("ChatGPT-Account-ID"))
					assert.Equal(t, "true", req.Header.Get("X-OpenAI-Fedramp"))
					assert.NotEmpty(t, req.Header.Get("originator"))
					assert.NotEmpty(t, req.Header.Get("x-codex-image-turn-id"))
				} else {
					assert.Empty(t, req.Header.Get("ChatGPT-Account-ID"))
					assert.Empty(t, req.Header.Get("x-codex-image-turn-id"))
				}
				body, err := io.ReadAll(req.Body)
				assert.NoError(t, err)
				assert.Contains(t, string(body), "draw a purple tree")
				http.Error(w, "image backend unavailable", http.StatusBadGateway)
			}))
			defer server.Close()
			r := newTestRouter(t)
			r.cfg.Codex.BaseURL = server.URL + "/custom"
			r.cfg.OpenAI.BaseURL = server.URL + "/custom"
			r.cfg.OpenAI.APIKey = "image-token"
			ctx := context.Background()
			require.NoError(t, codex.SaveCredential(ctx, r.storage, codex.Credential{
				AccessToken: "image-token", PlanType: "plus", AccountID: "account", FedRAMP: true,
			}))
			image, err := r.GenerateImage(ctx, llmapi.ModelEntry{Provider: provider}, llmapi.ImageRequest{Prompt: "draw a purple tree"})
			require.Error(t, err)
			assert.Empty(t, image)
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

type imageService struct {
	llmapi.Service
	canGenerate func(context.Context, llmapi.ModelEntry) (bool, error)
	generate    func(context.Context, llmapi.ModelEntry, llmapi.ImageRequest) (llmapi.Image, error)
}

func (s *imageService) CanGenerateImages(ctx context.Context, model llmapi.ModelEntry) (bool, error) {
	return s.canGenerate(ctx, model)
}

func (s *imageService) GenerateImage(ctx context.Context, model llmapi.ModelEntry, request llmapi.ImageRequest) (llmapi.Image, error) {
	return s.generate(ctx, model, request)
}

func TestRouter_ImageDelegation(t *testing.T) {
	for _, useAlias := range []bool{false, true} {
		for _, failure := range []error{nil, errors.New("backend failure")} {
			r := newTestRouter(t)
			ctx := context.Background()
			model := llmapi.ModelEntry{Provider: ProviderCustom, Name: "image-test", ContextWindow: 4096}
			r.customCatalog = []llmapi.ModelEntry{model}
			request := llmapi.ImageRequest{Prompt: "image", Images: [][]byte{[]byte("reference")}}
			want := llmapi.Image{PNG: []byte("image"), RequestID: "request"}
			r.custom = &imageService{
				Service: &fakeLocalService{},
				canGenerate: func(gotCtx context.Context, gotModel llmapi.ModelEntry) (bool, error) {
					assert.Equal(t, ctx, gotCtx)
					assert.Equal(t, model, gotModel)
					return true, failure
				},
				generate: func(gotCtx context.Context, gotModel llmapi.ModelEntry, gotRequest llmapi.ImageRequest) (llmapi.Image, error) {
					assert.Equal(t, ctx, gotCtx)
					assert.Equal(t, model, gotModel)
					assert.Equal(t, request, gotRequest)
					return want, failure
				},
			}
			input := model
			if useAlias {
				require.NoError(t, r.SetAlias(ctx, "images", ProviderCustom+"/"+model.Name, ""))
				input = llmapi.ModelEntry{Name: "images"}
			}
			available, err := r.CanGenerateImages(ctx, input)
			assert.True(t, available)
			require.ErrorIs(t, err, failure)
			got, err := r.GenerateImage(ctx, input, request)
			assert.Equal(t, want, got)
			require.ErrorIs(t, err, failure)
		}
	}
}

func TestRouter_ServiceForModel(t *testing.T) {
	canonical := llmapi.ModelEntry{Provider: ProviderCustom, Name: "test", ContextWindow: 4096}
	qualifiedAlias := llmapi.ModelEntry{Provider: ProviderCustom, Name: "alias"}
	for _, tc := range []struct {
		name   string
		input  llmapi.ModelEntry
		want   llmapi.ModelEntry
		closed bool
		err    string
	}{
		{name: "qualified", input: canonical, want: canonical},
		{name: "alias", input: llmapi.ModelEntry{Name: "alias"}, want: canonical},
		{name: "explicit provider bypasses alias", input: qualifiedAlias, want: qualifiedAlias},
		{name: "unknown bare name", input: llmapi.ModelEntry{Name: "unknown"}, err: "ModelEntry.Provider must be set"},
		{name: "unknown provider", input: llmapi.ModelEntry{Provider: "unknown"}, err: "no provider registered"},
		{name: "closed before alias lookup", input: llmapi.ModelEntry{Name: "alias"}, closed: true, err: ErrRouterClosed.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRouter(t)
			r.custom = &fakeLocalService{}
			r.customCatalog = []llmapi.ModelEntry{canonical}
			ctx := context.Background()
			require.NoError(t, r.SetAlias(ctx, "alias", ProviderCustom+"/"+canonical.Name, ""))
			if tc.closed {
				require.NoError(t, r.Close())
			}
			svc, model, err := r.serviceForModel(ctx, tc.input)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				assert.Nil(t, svc)
				return
			}
			require.NoError(t, err)
			assert.Same(t, r.custom, svc)
			assert.Equal(t, tc.want, model)
		})
	}
}

func TestRouter_UnknownProvider(t *testing.T) {
	r := newTestRouter(t)
	_, err := r.CreateCompletion(context.Background(),
		llmapi.ModelEntry{Name: "foo", Provider: "unknown"}, llmapi.Request{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `no provider registered for "unknown"`)

	_, err = r.CountTokens(llmapi.ModelEntry{Provider: "unknown"}, nil)
	require.Error(t, err)
}

func TestRouter_CustomDisabledWithoutURL(t *testing.T) {
	r := newTestRouter(t)
	_, err := r.CreateCompletion(context.Background(),
		llmapi.ModelEntry{Name: "x", Provider: ProviderCustom}, llmapi.Request{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "custom provider not configured")
}

func TestRouter_CustomCatalogSurfacesEntries(t *testing.T) {
	cfg := llm.DefaultConfig()
	cfg.Custom = llm.CustomConfig{
		URL:    "https://example.test/v1",
		APIKey: "k",
		AvailableModels: map[string]int{
			"my-model": 8192,
		},
	}
	r := newRouter(t, cfg, storagestub.NewInMemoryService(), &fakeLocalService{})

	got, err := r.GetModel(context.Background(),
		llmapi.ModelEntry{Provider: ProviderCustom, Name: "my-model"})
	require.NoError(t, err)
	assert.Equal(t, 8192, got.ContextWindow)
	assert.Equal(t, ProviderCustom, got.Provider)
}

func TestRouter_StaticCatalog(t *testing.T) {
	r := newTestRouter(t)
	seen := map[string]bool{}
	ctx := context.Background()
	it := r.Models()
	for {
		entry, ok := it.Next(ctx)
		if !ok {
			break
		}
		seen[entry.Provider] = true
	}
	// At least one entry per static provider should be present. Tracking
	// a provider set (not a name->provider map) keeps the assertion valid
	// even though claude and anthropic share identical model names.
	hasProvider := func(p string) bool { return seen[p] }
	assert.True(t, hasProvider(ProviderOpenAI), "no openai models")
	assert.True(t, hasProvider(ProviderAnthropic), "no anthropic models")
	assert.True(t, hasProvider(ProviderCodex), "no codex models")
	assert.True(t, hasProvider(ProviderClaude), "no claude models")
	assert.True(t, hasProvider(ProviderGemini), "no gemini models")
}

func TestRouter_Models_IncludesBedrock(t *testing.T) {
	r := newTestRouter(t)
	ctx := context.Background()
	it := r.Models()
	defer func() { _ = it.Close() }()

	var hasBedrock bool
	for {
		entry, ok := it.Next(ctx)
		if !ok {
			break
		}
		if entry.Provider == ProviderBedrock {
			hasBedrock = true
		}
	}
	assert.True(t, hasBedrock, "bedrock static catalog should be present without a key")
}

func TestRouter_ResolveBedrock_EmptyKeyUsesCredentialChain(t *testing.T) {
	ctx := context.Background()
	cfg := llm.DefaultConfig()
	r := newRouter(t, cfg, storagestub.NewInMemoryService(), &fakeLocalService{})

	svc, err := r.resolveBedrock(ctx)
	require.NoError(t, err)
	require.NotNil(t, svc)

	r.mu.Lock()
	_, cached := r.hostedClients[hostedCacheKey{provider: ProviderBedrock, apiKey: ""}]
	r.mu.Unlock()
	assert.True(t, cached, "the chain-authenticated client is cached under the empty key")
}

func TestRouter_ResolveBedrock_StoredKeyGetsOwnClient(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)

	chainSvc, err := r.resolveBedrock(ctx)
	require.NoError(t, err)

	require.NoError(t, r.AddProviderKey(ctx, ProviderBedrock, "work", "bedrock-key", "us-east-1"))
	keySvc, err := r.resolveBedrock(ctx)
	require.NoError(t, err)
	assert.NotSame(t, chainSvc, keySvc)

	again, err := r.resolveBedrock(ctx)
	require.NoError(t, err)
	assert.Same(t, keySvc, again, "repeated resolves must return the cached client")
}

func TestRouter_Resolve_Bedrock(t *testing.T) {
	r := newTestRouter(t)
	svc, err := r.resolve(context.Background(),
		llmapi.ModelEntry{Provider: ProviderBedrock, Name: bedrock.FlagshipModel()})
	require.NoError(t, err)
	assert.NotNil(t, svc)
}

func TestRouter_BuildHostedClient_BedrockVerifiesRegionalFlagship(t *testing.T) {
	r := newTestRouter(t)

	svc, model, err := r.buildHostedClient(ProviderBedrock, "bedrock-key", "us-east-1")
	require.NoError(t, err)
	require.NotNil(t, svc)
	assert.Equal(t, ProviderBedrock, model.Provider)
	assert.Equal(t, bedrock.FlagshipModel(), model.Name)

	_, model, err = r.buildHostedClient(ProviderBedrock, "bedrock-key", "eu-west-1")
	require.NoError(t, err)
	assert.Equal(t, bedrock.VerificationModelForRegion("eu-west-1"), model.Name)
}

func TestRouter_ResolveBedrock_RegionChangeGetsOwnClient(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)

	require.NoError(t, r.AddProviderKey(ctx, ProviderBedrock, "work", "bedrock-key", "us-east-1"))
	usSvc, err := r.resolveBedrock(ctx)
	require.NoError(t, err)

	require.NoError(t, r.AddProviderKey(ctx, ProviderBedrock, "work", "bedrock-key", "eu-west-1"))
	euSvc, err := r.resolveBedrock(ctx)
	require.NoError(t, err)
	assert.NotSame(t, usSvc, euSvc)
}

func TestRouter_Models_GeminiErrorDoesNotTruncate(t *testing.T) {
	r := newTestRouter(t)
	ctx := context.Background()
	it := r.Models()
	defer func() { _ = it.Close() }()

	providers := map[string]bool{}
	for {
		entry, ok := it.Next(ctx)
		if !ok {
			break
		}
		providers[entry.Provider] = true
	}
	assert.True(t, providers[ProviderOpenAI], "openai dropped")
	assert.True(t, providers[ProviderAnthropic], "anthropic dropped")
	assert.True(t, providers[ProviderCodex], "codex dropped")
}

func TestRouter_Models_GeminiStaticWithoutKey(t *testing.T) {
	cfg := llm.DefaultConfig()
	cfg.Gemini.APIKey = ""
	r := newRouter(t, cfg, storagestub.NewInMemoryService(), &fakeLocalService{})

	ctx := context.Background()
	it := r.Models()
	defer func() { _ = it.Close() }()

	var hasGemini bool
	for {
		entry, ok := it.Next(ctx)
		if !ok {
			break
		}
		if entry.Provider == ProviderGemini {
			hasGemini = true
		}
	}
	assert.True(t, hasGemini, "gemini static catalog should be present without a key")
}

func TestRouter_GetModel_RequiresProvider(t *testing.T) {
	r := newTestRouter(t)
	// gpt-5.5 collides across openai and codex catalogs.
	_, err := r.GetModel(context.Background(), llmapi.ModelEntry{Name: "gpt-5.5"})
	assert.ErrorIs(t, err, llmapi.ErrModelNotFound, "GetModel must reject empty Provider")
}

func TestRouter_GetModel_QualifiedDisambiguates(t *testing.T) {
	r := newTestRouter(t)
	ctx := context.Background()

	got, err := r.GetModel(ctx, llmapi.ModelEntry{Provider: ProviderCodex, Name: "gpt-5.5"})
	require.NoError(t, err)
	assert.Equal(t, ProviderCodex, got.Provider)

	got, err = r.GetModel(ctx, llmapi.ModelEntry{Provider: ProviderOpenAI, Name: "gpt-5.5"})
	require.NoError(t, err)
	assert.Equal(t, ProviderOpenAI, got.Provider)
}

func TestRouter_GetModel_ClaudeDisambiguates(t *testing.T) {
	r := newTestRouter(t)
	ctx := context.Background()

	// claude-opus-4-8 collides across the anthropic and claude catalogs;
	// a bare-name lookup must fail.
	_, err := r.GetModel(ctx, llmapi.ModelEntry{Name: "claude-opus-4-8"})
	assert.ErrorIs(t, err, llmapi.ErrModelNotFound, "bare-name claude-opus-4-8 must require a provider")

	got, err := r.GetModel(ctx, llmapi.ModelEntry{Provider: ProviderClaude, Name: "claude-opus-4-8"})
	require.NoError(t, err)
	assert.Equal(t, ProviderClaude, got.Provider)

	got, err = r.GetModel(ctx, llmapi.ModelEntry{Provider: ProviderAnthropic, Name: "claude-opus-4-8"})
	require.NoError(t, err)
	assert.Equal(t, ProviderAnthropic, got.Provider)
}

func TestRouter_ResolveClaude_NotLoggedIn(t *testing.T) {
	r := newRouter(t, llm.DefaultConfig(), storagestub.NewInMemoryService(), &fakeLocalService{})
	_, err := r.resolveClaude(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no claude credential found")
	assert.Contains(t, err.Error(), "models providers claude login")
}

func TestRouter_Resolve_RejectsEmptyProvider(t *testing.T) {
	r := newTestRouter(t)
	_, err := r.resolve(context.Background(), llmapi.ModelEntry{Name: "gpt-5.5"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ModelEntry.Provider must be set")
}

func TestRouter_ResolveHosted_StorageWinsOverConfig(t *testing.T) {
	ctx := context.Background()
	cfg := llm.DefaultConfig()
	cfg.OpenAI.APIKey = "config-key"
	storage := storagestub.NewInMemoryService()
	r := newRouter(t, cfg, storage, &fakeLocalService{})
	require.NoError(t, r.AddProviderKey(ctx, ProviderOpenAI, "work", "storage-key", ""))

	svc, err := r.resolveOpenAI(ctx)
	require.NoError(t, err)
	require.NotNil(t, svc)

	r.mu.Lock()
	_, fromStorage := r.hostedClients[hostedCacheKey{provider: ProviderOpenAI, apiKey: "storage-key"}]
	_, fromConfig := r.hostedClients[hostedCacheKey{provider: ProviderOpenAI, apiKey: "config-key"}]
	r.mu.Unlock()
	assert.True(t, fromStorage, "client should be keyed by the storage key")
	assert.False(t, fromConfig, "config key must not be used when storage has a key")
}

func TestRouter_ResolveHosted_FallsBackToConfig(t *testing.T) {
	ctx := context.Background()
	cfg := llm.DefaultConfig()
	cfg.Anthropic.APIKey = "config-key"
	r := newRouter(t, cfg, storagestub.NewInMemoryService(), &fakeLocalService{})

	svc, err := r.resolveAnthropic(ctx)
	require.NoError(t, err)
	require.NotNil(t, svc)

	svc2, err := r.resolveAnthropic(ctx)
	require.NoError(t, err)
	assert.Same(t, svc, svc2, "repeated resolves must return the cached client")
}

func TestRouter_ResolveHosted_ErrorWhenUnset(t *testing.T) {
	ctx := context.Background()
	cfg := llm.DefaultConfig()
	cfg.OpenAI.APIKey = ""
	cfg.Anthropic.APIKey = ""
	cfg.Gemini.APIKey = ""
	r := newRouter(t, cfg, storagestub.NewInMemoryService(), &fakeLocalService{})

	_, err := r.resolveOpenAI(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "openai api key not configured")

	_, err = r.resolveAnthropic(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "anthropic api key not configured")

	_, err = r.resolveGemini(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gemini api key not configured")
}

type verifyService struct {
	events []llmapi.Event
}

func (s *verifyService) CreateCompletion(
	_ context.Context, _ llmapi.ModelEntry, _ llmapi.Request,
) (iterator.Iterator[llmapi.Event], error) {
	return iterator.FromSlice(s.events), nil
}
func (s *verifyService) CountTokens(_ llmapi.ModelEntry, _ []llmapi.Message) (int, error) {
	return 0, nil
}
func (s *verifyService) Models() iterator.Iterator[llmapi.ModelEntry] {
	return iterator.FromSlice[llmapi.ModelEntry](nil)
}
func (s *verifyService) GetModel(_ context.Context, _ llmapi.ModelEntry) (llmapi.ModelEntry, error) {
	return llmapi.ModelEntry{}, llmapi.ErrModelNotFound
}

func (s *verifyService) CanGenerateImages(context.Context, llmapi.ModelEntry) (bool, error) {
	return false, nil
}

func (s *verifyService) GenerateImage(context.Context, llmapi.ModelEntry, llmapi.ImageRequest) (llmapi.Image, error) {
	return llmapi.Image{}, llmapi.ErrImageGenerationUnsupported
}

func TestRouter_VerifyProviderKey_Success(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	r.newHostedClient = func(_, _, _ string) (llmapi.Service, llmapi.ModelEntry, error) {
		return &verifyService{events: []llmapi.Event{{Type: llmapi.EventTextDelta, Text: "ok"}}},
			llmapi.ModelEntry{Name: "m", Provider: ProviderOpenAI}, nil
	}
	require.NoError(t, r.VerifyProviderKey(ctx, ProviderOpenAI, "good-key", ""))
}

func TestRouter_VerifyProviderKey_AuthError(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	authErr := errors.New("invalid api key")
	r.newHostedClient = func(_, _, _ string) (llmapi.Service, llmapi.ModelEntry, error) {
		return &verifyService{events: []llmapi.Event{{Type: llmapi.EventStreamError, Error: authErr}}},
			llmapi.ModelEntry{Name: "m", Provider: ProviderOpenAI}, nil
	}
	err := r.VerifyProviderKey(ctx, ProviderOpenAI, "bad-key", "")
	require.Error(t, err)
	assert.ErrorIs(t, err, authErr)
}

func TestRouter_Resolve_Gemini(t *testing.T) {
	r := newTestRouter(t)
	ctx := context.Background()
	svc, err := r.resolve(ctx,
		llmapi.ModelEntry{Provider: ProviderGemini, Name: gemini.Gemini_4_Carbon})
	require.NoError(t, err)
	require.NotNil(t, svc)

	svc2, err := r.resolve(ctx,
		llmapi.ModelEntry{Provider: ProviderGemini, Name: gemini.Gemini_4_Carbon})
	require.NoError(t, err)
	assert.Same(t, svc, svc2, "repeated resolves must return the cached client")
}

func TestRouter_CreateCompletion_RejectsEmptyProvider(t *testing.T) {
	r := newTestRouter(t)
	_, err := r.CreateCompletion(context.Background(),
		llmapi.ModelEntry{Name: "gpt-5.5"}, llmapi.Request{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ModelEntry.Provider must be set")

	_, err = r.CountTokens(llmapi.ModelEntry{Name: "gpt-5.5"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ModelEntry.Provider must be set")
}

// fakeLocalService satisfies localService with no off-heap resources. It
// counts CreateCompletion dispatches and Close calls so tests can assert
// the router delegates ProviderLocal to the injected backend and closes it
// exactly once on teardown.
type fakeLocalService struct {
	dispatches atomic.Int32
	closes     atomic.Int32
}

func (f *fakeLocalService) CreateCompletion(
	_ context.Context, _ llmapi.ModelEntry, _ llmapi.Request,
) (iterator.Iterator[llmapi.Event], error) {
	f.dispatches.Add(1)
	return iterator.FromSlice[llmapi.Event](nil), nil
}
func (f *fakeLocalService) CountTokens(_ llmapi.ModelEntry, _ []llmapi.Message) (int, error) {
	return 0, nil
}
func (f *fakeLocalService) Models() iterator.Iterator[llmapi.ModelEntry] {
	return iterator.FromSlice[llmapi.ModelEntry](nil)
}
func (f *fakeLocalService) GetModel(_ context.Context, _ llmapi.ModelEntry) (llmapi.ModelEntry, error) {
	return llmapi.ModelEntry{}, llmapi.ErrModelNotFound
}

func (f *fakeLocalService) CanGenerateImages(context.Context, llmapi.ModelEntry) (bool, error) {
	return false, nil
}

func (f *fakeLocalService) GenerateImage(context.Context, llmapi.ModelEntry, llmapi.ImageRequest) (llmapi.Image, error) {
	return llmapi.Image{}, llmapi.ErrImageGenerationUnsupported
}

func (f *fakeLocalService) Close() error { f.closes.Add(1); return nil }

func localModel(name string, ctxWindow int) llmapi.ModelEntry {
	return llmapi.ModelEntry{
		Name:          name,
		Provider:      ProviderLocal,
		BaseURL:       "/models/" + name + ".gguf",
		ContextWindow: ctxWindow,
	}
}

func TestRouterResolveLocal_DelegatesToBackend(t *testing.T) {
	r, local := newTestRouterWithLocal(t)

	for range 10 {
		_, err := r.CreateCompletion(context.Background(), localModel("m1", 4096), llmapi.Request{})
		require.NoError(t, err)
	}
	_, err := r.CreateCompletion(context.Background(), localModel("m2", 8192), llmapi.Request{})
	require.NoError(t, err)
	assert.Equal(t, int32(11), local.dispatches.Load())
}

func TestRouterClose_ClosesLocalBackend(t *testing.T) {
	r, local := newTestRouterWithLocal(t)

	_, err := r.CreateCompletion(context.Background(), localModel("a", 4096), llmapi.Request{})
	require.NoError(t, err)
	require.NoError(t, r.Close())
	assert.Equal(t, int32(1), local.closes.Load())
}

func TestRouterClose_Idempotent(t *testing.T) {
	r, local := newTestRouterWithLocal(t)

	require.NoError(t, r.Close())
	require.NoError(t, r.Close())
	assert.Equal(t, int32(1), local.closes.Load())
}

func TestRouterClose_ClosesSearch(t *testing.T) {
	reg, err := llamacpp.NewRegistry(t.TempDir())
	require.NoError(t, err)
	errStuck := errors.New("embedding server did not stop")
	var closes atomic.Int32
	search := newSearchService(t, reg, func() error { closes.Add(1); return errStuck })
	local := &fakeLocalService{}
	r := New(llm.DefaultConfig(), reg, storagestub.NewInMemoryService(), local, search)
	require.Same(t, search, r.SearchService())
	root, _ := openSearchIndex(t, r)

	require.ErrorIs(t, r.Close(), errStuck)
	require.NoError(t, r.Close())
	assert.Equal(t, int32(1), closes.Load())
	assert.Equal(t, int32(1), local.closes.Load(), "a failed search close must still close the local backend")
	_, open := search.Index(root)
	assert.False(t, open, "closing the router closes the open indexes")
}

func TestRouterSemanticSearch(t *testing.T) {
	const hint = "models local download ggml-org/embeddinggemma-2-GGUF:Q8_0"
	tests := []struct {
		name       string
		downloaded bool
		model      llmapi.ModelEntry
		meaning    bool
	}{
		{"no model before it is downloaded answers by words", false, llmapi.ModelEntry{}, false},
		{"no model is the search alias", true, llmapi.ModelEntry{}, true},
		{"search alias before the model is downloaded answers by words", false, llmapi.ModelEntry{Name: SearchAlias}, false},
		{"search alias with the model downloaded answers by meaning", true, llmapi.ModelEntry{Name: SearchAlias}, true},
		{"qualified local model", true, llmapi.ModelEntry{Name: searchModel, Provider: ProviderLocal}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r := newTestRouter(t)
			t.Cleanup(func() { _ = r.Close() })
			if tt.downloaded {
				seedLocalModel(t, r.LocalRegistry(), searchModel)
			}
			root, notify := openSearchIndex(t, r)

			it, st, err := r.SemanticSearch(ctx, root,
				searchapi.SemanticRequest{Query: "invoice sales tax", Model: tt.model, Meaning: true})
			require.NoError(t, err)
			assert.Equal(t, !tt.meaning, st.WordsOnly, "%+v", st)
			hits, err := iterator.ToSlice(ctx, it)
			require.NoError(t, err)
			require.NotEmpty(t, hits)
			assert.Equal(t, "billing/invoice.go", hits[0].Path)
			assert.Equal(t, tt.meaning, hits[0].Cosine != 0, "cosine %v", hits[0].Cosine)

			var hinted bool
			for _, n := range notify.Active() {
				hinted = hinted || strings.Contains(n.Msg, hint)
			}
			assert.Equal(t, !tt.downloaded, hinted, "%v", notify.Active())
		})
	}
}

func TestRouterSemanticSearch_Errors(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	t.Cleanup(func() { _ = r.Close() })
	root, _ := openSearchIndex(t, r)

	_, _, err := r.SemanticSearch(ctx, root, searchapi.SemanticRequest{
		Query: "invoice", Model: llmapi.ModelEntry{Name: openai.GPT5Dot5, Provider: ProviderOpenAI},
	})
	assert.ErrorIs(t, err, searchapi.ErrUnsupported, "a hosted model cannot search")

	_, _, err = r.SemanticSearch(ctx, workspaceapi.Join(root, "elsewhere"), searchapi.SemanticRequest{Query: "invoice"})
	assert.ErrorIs(t, err, llmsearch.ErrNoIndex)

	require.NoError(t, r.Close())
	_, _, err = r.SemanticSearch(ctx, root, searchapi.SemanticRequest{Query: "invoice"})
	assert.ErrorIs(t, err, ErrRouterClosed)
}

func TestRouterResolveSearchModel(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	t.Cleanup(func() { _ = r.Close() })
	explicit := llmapi.ModelEntry{Name: openai.GPT5Dot5, Provider: ProviderOpenAI}

	got, err := r.ResolveSearchModel(ctx, searchapi.SemanticRequest{Query: "invoice"})
	require.NoError(t, err)
	assert.Equal(t, searchapi.SemanticRequest{Query: "invoice", Model: r.SearchService().ConfiguredModel()}, got,
		"an unset search alias is the configured model")

	got, err = r.ResolveSearchModel(ctx, searchapi.SemanticRequest{Model: explicit})
	require.NoError(t, err)
	assert.Equal(t, explicit, got.Model)

	require.NoError(t, r.SetAlias(ctx, SearchAlias, "openai/"+openai.GPT5Dot5, ""))
	got, err = r.ResolveSearchModel(ctx, searchapi.SemanticRequest{})
	require.NoError(t, err)
	assert.Equal(t, ProviderOpenAI, got.Model.Provider)
	assert.Equal(t, openai.GPT5Dot5, got.Model.Name)
}

func TestRouterResolveLocal_RejectsAfterClose(t *testing.T) {
	r, _ := newTestRouterWithLocal(t)
	require.NoError(t, r.Close())

	_, err := r.CreateCompletion(context.Background(), localModel("m", 4096), llmapi.Request{})
	require.ErrorIs(t, err, ErrRouterClosed)

	_, err = r.CountTokens(localModel("m", 4096), nil)
	require.ErrorIs(t, err, ErrRouterClosed)
}

func TestRouterConcurrentDispatch(t *testing.T) {
	r, _ := newTestRouterWithLocal(t)

	models := []llmapi.ModelEntry{
		localModel("m1", 4096),
		localModel("m2", 8192),
		localModel("m3", 4096),
	}

	var wg sync.WaitGroup
	for i := range 32 {
		model := models[i%len(models)]
		wg.Go(func() {
			if it, err := r.CreateCompletion(context.Background(), model, llmapi.Request{}); err == nil {
				_ = it.Close()
			}
			_, _ = r.CountTokens(model, nil)
		})
	}
	wg.Go(func() {
		_ = r.Close()
	})
	wg.Wait()
}
