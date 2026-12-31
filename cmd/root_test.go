package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericclioptions"

	"github.com/bakito/kubexporter/internal/types"
)

func TestReadConfigFileLocation(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		path := filepath.Join(dir, name+".yaml")
		if err := os.WriteFile(path, []byte("target: "+name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	envFile := write("from-env")
	flagFile := write("from-flag")
	missing := filepath.Join(dir, "missing.yaml")

	tests := []struct {
		name       string
		env        string
		args       []string
		wantFile   string
		wantTarget string
		wantErr    error
	}{
		{name: "neither set", wantTarget: types.DefaultTarget},
		{name: "env only", env: envFile, wantFile: envFile, wantTarget: "from-env"},
		{name: "flag only", args: []string{"--config", flagFile}, wantFile: flagFile, wantTarget: "from-flag"},
		{
			name: "flag over env", env: envFile, args: []string{"--config", flagFile},
			wantFile: flagFile, wantTarget: "from-flag",
		},
		{name: "empty flag ignores env", env: envFile, args: []string{"--config", ""}, wantTarget: types.DefaultTarget},
		{name: "missing env file", env: missing, wantErr: os.ErrNotExist},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(types.EnvConfig, tt.env)
			oldCfgFile := cfgFile
			t.Cleanup(func() { cfgFile = oldCfgFile })

			cmd := &cobra.Command{}
			cmd.Flags().StringVar(&cfgFile, "config", "", "")
			if err := cmd.ParseFlags(tt.args); err != nil {
				t.Fatal(err)
			}

			config, err := readConfig(cmd, genericclioptions.NewConfigFlags(true), printFlags)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected error %v, got %v", tt.wantErr, err)
			}
			if tt.wantErr != nil {
				return
			}
			if config.ConfigFile() != tt.wantFile {
				t.Errorf("expected config file %q, got %q", tt.wantFile, config.ConfigFile())
			}
			if filepath.Base(config.Target) != tt.wantTarget {
				t.Errorf("expected target %q, got %q", tt.wantTarget, config.Target)
			}
		})
	}
}

func TestReadConfigProgress(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(file, []byte("progress: none\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// only modes that are not changed without a terminal are used
	tests := []struct {
		name    string
		env     string
		file    string
		args    []string
		want    types.Progress
		wantErr bool
	}{
		{name: "env only", env: "none", want: types.ProgressNone},
		{name: "config file only", file: file, want: types.ProgressNone},
		{name: "env over config file", env: "simple", file: file, want: types.ProgressSimple},
		{name: "flag over env", env: "none", args: []string{"--progress", "simple"}, want: types.ProgressSimple},
		{name: "flag over invalid env", env: "invalid", args: []string{"--progress", "simple"}, want: types.ProgressSimple},
		{
			name: "flag over env and config file", env: "none", file: file, args: []string{"--progress", "simple"},
			want: types.ProgressSimple,
		},
		{name: "invalid env", env: "invalid", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(types.EnvConfig, tt.file)
			t.Setenv(types.EnvProgress, tt.env)

			cmd := &cobra.Command{}
			cmd.Flags().StringP(cflagP("progress", "p", string(types.ProgressBar)))
			if err := cmd.ParseFlags(tt.args); err != nil {
				t.Fatal(err)
			}

			config, err := readConfig(cmd, genericclioptions.NewConfigFlags(true), printFlags)
			if (err != nil) != tt.wantErr {
				t.Fatalf("expected error %v, got %v", tt.wantErr, err)
			}
			if err == nil && config.Progress != tt.want {
				t.Errorf("expected progress %q, got %q", tt.want, config.Progress)
			}
		})
	}
}
