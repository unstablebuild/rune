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

package semanticsetup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"unstable.build/rune/internal/llm/llamacpp"
	"unstable.build/rune/internal/llm/llamacpp/ociregistry"
	"unstable.build/rune/internal/llm/llmsearch"
)

const testModel = "huggingface.co/ggml-org/embeddinggemma-2-GGUF:Q8_0"

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

type stubServer struct {
	installed, outdated bool
	// stillOld keeps the server outdated when it is installed.
	stillOld bool
	err      error
	installs int
}

func (s *stubServer) Installed(context.Context) (installed, outdated bool, _ error) {
	return s.installed, s.outdated, nil
}

func (s *stubServer) Install(_ context.Context, pw repl.ProgressWriter) error {
	s.installs++
	if s.err != nil {
		return s.err
	}
	pw.Progress(1, 1, "packages")
	s.installed, s.outdated = true, s.stillOld
	return nil
}

// stubDownloader downloads a model by writing it into the registry as a
// download would.
type stubDownloader struct {
	reg       *llamacpp.Registry
	err       error
	downloads int
}

func (d *stubDownloader) Download(_ context.Context, ref llamacpp.Reference, progress llamacpp.ProgressFunc) (
	*llamacpp.DownloadResult, error,
) {
	d.downloads++
	progress(0, 10)
	if d.err != nil {
		return nil, d.err
	}
	body := []byte("gguf " + ref.String())
	sum := sha256.Sum256(body)
	blobs := filepath.Join(d.reg.Root(), "blobs")
	if err := os.MkdirAll(blobs, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(blobs, "sha256-"+hex.EncodeToString(sum[:])), body, 0o644); err != nil {
		return nil, err
	}
	manifest, err := json.Marshal(ociregistry.Manifest{
		SchemaVersion: 2,
		MediaType:     ociregistry.MediaTypeDockerManifestV2,
		Layers: []ociregistry.Descriptor{{
			MediaType: ociregistry.MediaTypeOllamaModel,
			Digest:    "sha256:" + hex.EncodeToString(sum[:]), Size: int64(len(body)),
		}},
	})
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(d.reg.Root(), "manifests", ref.Host, filepath.FromSlash(ref.Repository))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, ref.Tag), manifest, 0o644); err != nil {
		return nil, err
	}
	progress(10, 10)
	return &llamacpp.DownloadResult{Reference: ref}, nil
}

type recordingProgress struct{ reports []string }

func (p *recordingProgress) Progress(done, total int64, units string) {
	p.reports = append(p.reports, fmt.Sprintf("%d/%d %s", done, total, units))
}

func newSetup(t *testing.T, server *stubServer, model string) (Setup, *stubDownloader) {
	t.Helper()
	reg, err := llamacpp.NewRegistry(t.TempDir())
	require.NoError(t, err)
	search := llmsearch.New(llmsearch.Config{Model: model, Options: llmsearch.DefaultOptions()},
		llmsearch.NewFakeEmbedderFactory(), reg, nopCloser{})
	t.Cleanup(func() { _ = search.Close() })
	models := &stubDownloader{reg: reg}
	return Setup{Server: server, Models: models, Search: search}, models
}

func TestSetupNeeds(t *testing.T) {
	tests := []struct {
		name   string
		server stubServer
		want   Needs
	}{
		{name: "nothing installed", want: Needs{Server: true, Model: true}},
		{name: "outdated server", server: stubServer{installed: true, outdated: true}, want: Needs{Upgrade: true, Model: true}},
		{name: "server", server: stubServer{installed: true}, want: Needs{Model: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newSetup(t, &tt.server, testModel)
			got, err := s.Needs(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.True(t, got.Any())
		})
	}
}

func TestSetupSteps(t *testing.T) {
	tests := []struct {
		name  string
		need  Needs
		model string
		want  []string
	}{
		{
			name: "both", need: Needs{Server: true, Model: true}, model: testModel,
			want: []string{
				"installing the **llama-server** package",
				"downloading the **ggml-org/embeddinggemma-2-GGUF:Q8_0** model from Hugging Face",
			},
		},
		{
			name: "server", need: Needs{Server: true}, model: testModel,
			want: []string{"installing the **llama-server** package"},
		},
		{
			name: "upgrade", need: Needs{Upgrade: true}, model: testModel,
			want: []string{"upgrading the **llama-server** package"},
		},
		{
			name: "model from elsewhere", need: Needs{Model: true}, model: "registry.example.com/x/y:Q4",
			want: []string{"downloading the **x/y:Q4** model from registry.example.com"},
		},
		{name: "nothing", model: testModel},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newSetup(t, &stubServer{}, tt.model)
			assert.Equal(t, tt.want, s.Steps(tt.need))
		})
	}
}

func TestSetupRun(t *testing.T) {
	tests := []struct {
		name          string
		server        stubServer
		need          Needs
		downloadErr   error
		wantErr       string
		wantReports   []string
		wantInstalls  int
		wantDownloads int
		wantModel     bool
	}{
		{
			name: "everything", need: Needs{Server: true, Model: true},
			wantReports:  []string{"1/1 packages", "0/10 bytes", "10/10 bytes"},
			wantInstalls: 1, wantDownloads: 1, wantModel: true,
		},
		{
			name: "model only", server: stubServer{installed: true}, need: Needs{Model: true},
			wantReports: []string{"0/10 bytes", "10/10 bytes"}, wantDownloads: 1, wantModel: true,
		},
		{name: "nothing", server: stubServer{installed: true}},
		{
			name: "install fails", server: stubServer{err: errors.New("offline")}, need: Needs{Server: true, Model: true},
			wantErr: "install llama-server: offline", wantInstalls: 1,
		},
		{
			name: "latest still too old", server: stubServer{installed: true, outdated: true, stillOld: true},
			need:        Needs{Upgrade: true, Model: true},
			wantErr:     "the latest llama-server package is too old to run the embedding model",
			wantReports: []string{"1/1 packages"}, wantInstalls: 1,
		},
		{
			name: "download fails", server: stubServer{installed: true}, need: Needs{Model: true},
			downloadErr: errors.New("network down"),
			wantErr:     "download ggml-org/embeddinggemma-2-GGUF:Q8_0: network down",
			wantReports: []string{"0/10 bytes"}, wantDownloads: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, models := newSetup(t, &tt.server, testModel)
			models.err = tt.downloadErr
			pw := &recordingProgress{}
			err := s.Run(context.Background(), tt.need, pw)
			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantReports, pw.reports)
			assert.Equal(t, tt.wantInstalls, tt.server.installs)
			assert.Equal(t, tt.wantDownloads, models.downloads)
			_, err = s.Search.EmbeddingModel(context.Background())
			assert.Equal(t, tt.wantModel, err == nil)
		})
	}
}
