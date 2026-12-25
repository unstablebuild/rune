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

// Package semanticsetup sets up what meaning search runs on: the
// llama-server package and the embedding model, which Rune ships neither
// of. The searchsemantic command and the console's directory indexing
// share it, each reporting progress its own way.
package semanticsetup

import (
	"context"
	"errors"
	"fmt"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"unstable.build/rune/internal/llm/llamacpp"
	"unstable.build/rune/internal/llm/llmsearch"
)

// DownloadUnits are the units Download reports its progress in.
const DownloadUnits = "bytes"

// Server is the llama-server that meaning search runs the embedding model
// on.
type Server interface {
	// Installed reports whether it is installed, and whether the version
	// installed is too old to run the embedding model, without offering to
	// install it.
	Installed(ctx context.Context) (installed, outdated bool, err error)
	// Install installs its latest version, reporting progress to pw.
	Install(ctx context.Context, pw repl.ProgressWriter) error
}

// Downloader downloads local models; *llamacpp.Registry is one.
type Downloader interface {
	Download(ctx context.Context, ref llamacpp.Reference, progress llamacpp.ProgressFunc) (
		*llamacpp.DownloadResult, error)
}

// Setup is what meaning search is set up with. Every field is required.
type Setup struct {
	Server Server
	Models Downloader
	// Search knows the embedding model.
	Search *llmsearch.Service
}

// Needs is what meaning search is missing.
type Needs struct {
	// Server is set when llama-server is not installed, and Upgrade when
	// the version installed is too old.
	Server, Upgrade bool
	// Model is set when the embedding model is not downloaded.
	Model bool
}

// Any reports whether anything is missing.
func (n Needs) Any() bool { return n.Server || n.Upgrade || n.Model }

// Needs reports what meaning search is missing.
func (s Setup) Needs(ctx context.Context) (Needs, error) {
	installed, outdated, err := s.Server.Installed(ctx)
	if err != nil {
		return Needs{}, fmt.Errorf("llama-server: %w", err)
	}
	_, err = s.Search.EmbeddingModel(ctx)
	if err != nil && !errors.Is(err, llmapi.ErrModelNotFound) {
		return Needs{}, err
	}
	return Needs{Server: !installed, Upgrade: outdated, Model: err != nil}, nil
}

// Steps describes what Run does for n, in Markdown, for prompts:
// "installing the **llama-server** package", then the download.
func (s Setup) Steps(n Needs) []string {
	var steps []string
	switch {
	case n.Server:
		steps = append(steps, "installing the **llama-server** package")
	case n.Upgrade:
		steps = append(steps, "upgrading the **llama-server** package")
	}
	if n.Model {
		name, from := ModelSource(s.Search.ConfiguredModel().Name)
		steps = append(steps, fmt.Sprintf("downloading the **%s** model from %s", name, from))
	}
	return steps
}

// Run sets up what n says is missing: Install, then Download, both
// reporting to pw.
func (s Setup) Run(ctx context.Context, n Needs, pw repl.ProgressWriter) error {
	if err := s.Install(ctx, n, pw); err != nil {
		return err
	}
	if n.Model {
		return s.Download(ctx, pw)
	}
	return nil
}

// Install installs or upgrades llama-server when n says it is missing or
// too old, reporting to pw. It fails when the latest version is still too
// old.
func (s Setup) Install(ctx context.Context, n Needs, pw repl.ProgressWriter) error {
	if !n.Server && !n.Upgrade {
		return nil
	}
	if err := s.Server.Install(ctx, pw); err != nil {
		return fmt.Errorf("install llama-server: %w", err)
	}
	if _, outdated, err := s.Server.Installed(ctx); err == nil && outdated {
		return errors.New("the latest llama-server package is too old to run the embedding model")
	}
	return nil
}

// Download downloads the embedding model, reporting to pw in
// DownloadUnits.
func (s Setup) Download(ctx context.Context, pw repl.ProgressWriter) error {
	model := s.Search.ConfiguredModel().Name
	name, _ := ModelSource(model)
	ref, err := llamacpp.ParseReference(model)
	if err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	if _, err := s.Models.Download(ctx, ref, func(done, total int64) {
		pw.Progress(done, total, DownloadUnits)
	}); err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	return nil
}

// ModelSource splits a model reference into what the user knows it by and
// where it comes from.
func ModelSource(model string) (name, from string) {
	ref, err := llamacpp.ParseReference(model)
	if err != nil {
		return model, "its registry"
	}
	from = ref.Host
	if from == llamacpp.DefaultRegistryHost {
		from = "Hugging Face"
	}
	ref.Host = ""
	return ref.String(), from
}
