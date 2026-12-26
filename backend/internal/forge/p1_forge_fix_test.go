package forge

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/clitool"
)

func TestEnvForHostUsesPlatformHostEnv(t *testing.T) {
	dir := t.TempDir()
	s := &Service{
		GH:   clitool.New(clitool.ToolGH, filepath.Join(dir, "gh")),
		Glab: clitool.New(clitool.ToolGlab, filepath.Join(dir, "glab")),
	}
	ghEnv := strings.Join(s.EnvForHost(s.GH, "github.example.com"), "\n")
	if !strings.Contains(ghEnv, "GH_HOST=github.example.com") || strings.Contains(ghEnv, "GITLAB_HOST=") {
		t.Fatalf("GH env wrong: %s", ghEnv)
	}
	glEnv := strings.Join(s.EnvForHost(s.Glab, "gitlab.example.com"), "\n")
	if !strings.Contains(glEnv, "GITLAB_HOST=gitlab.example.com") || strings.Contains(glEnv, "GH_HOST=") {
		t.Fatalf("glab env must set GITLAB_HOST and not GH_HOST, got: %s", glEnv)
	}
}

func TestSnapshotReturnsErrorWhenCLIMissingInsteadOfPanic(t *testing.T) {
	s := &Service{GH: clitool.New(clitool.ToolGH, filepath.Join(t.TempDir(), "missing-gh"))}
	_, err := s.Snapshot(context.Background(), PRRef{Forge: "github", Host: "github.com", Owner: "o", Repo: "r", Number: 1})
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("expected ErrNotInstalled, got %v", err)
	}
}
