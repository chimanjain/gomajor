package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/chimanjain/gomajor/internal/testutil"
	"github.com/chimanjain/gomajor/pkg/config"
)

func TestResolveModFile(t *testing.T) {
	tests := []struct {
		name      string
		createMod bool
		wantErr   bool
	}{
		{
			name:      "FindsInCwd",
			createMod: true,
			wantErr:   false,
		},
		{
			name:      "ErrorWhenMissing",
			createMod: false,
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()

			if tt.createMod {
				testutil.WriteModFile(t, dir, "module example.com/test\n\ngo 1.21\n")
			}

			t.Chdir(dir)

			got, err := resolveModFile()
			if (err != nil) != tt.wantErr {
				t.Fatalf("resolveModFile() returned error = %v, wantErr = %v", err, tt.wantErr)
			}

			if !tt.wantErr {
				wantPath := filepath.Join(dir, "go.mod")
				if got != wantPath {
					t.Errorf("resolveModFile() = %q, want %q", got, wantPath)
				}
			}
		})
	}
}

func parseTestCmd(t *testing.T, args []string) *config.Config {
	t.Helper()
	cmd := NewRootCmd()
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	cfg, err := parseConfig(cmd)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	return cfg
}

func TestRootCmd(t *testing.T) {
	t.Run("Flags", func(t *testing.T) {
		tests := []struct {
			name  string
			args  []string
			check func(t *testing.T, cfg *config.Config)
		}{
			{"Defaults", nil, func(t *testing.T, cfg *config.Config) {
				if cfg.MaxProbe != 5 {
					t.Errorf("MaxProbe = %v, want 5", cfg.MaxProbe)
				}
			}},
			{"MaxProbe_Capped", []string{"-m", "999"}, func(t *testing.T, cfg *config.Config) {
				if cfg.MaxProbe != 50 {
					t.Errorf("MaxProbe = %v, want 50 (capped)", cfg.MaxProbe)
				}
			}},
			{"Github_SingleRepo", []string{"-g", "owner/repo"}, func(t *testing.T, cfg *config.Config) {
				if !slices.Equal(cfg.GitHubRepos, []string{"owner/repo"}) {
					t.Errorf("GitHubRepos = %v", cfg.GitHubRepos)
				}
			}},
			{"Github_CommaSeparated", []string{"-g", "owner/repo1,github.com/owner/repo2"}, func(t *testing.T, cfg *config.Config) {
				if !slices.Equal(cfg.GitHubRepos, []string{"owner/repo1", "github.com/owner/repo2"}) {
					t.Errorf("GitHubRepos = %v", cfg.GitHubRepos)
				}
			}},
			{"Verbose", []string{"--verbose"}, func(t *testing.T, cfg *config.Config) {
				if !cfg.Verbose {
					t.Errorf("Verbose = %v, want true", cfg.Verbose)
				}
			}},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				cfg := parseTestCmd(t, tt.args)
				tt.check(t, cfg)
			})
		}
	})

	t.Run("Version", func(t *testing.T) {
		cmd := NewRootCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--version"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if strings.TrimRight(buf.String(), "\r\n") != Version {
			t.Errorf("got %q, want %q", buf.String(), Version+"\n")
		}
	})

	t.Run("Help", func(t *testing.T) {
		cmd := NewRootCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--help"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		got := buf.String()
		if !strings.Contains(got, "A tool that parses a go.mod file") || !strings.Contains(got, "Usage:") {
			t.Errorf("expected help output, got: %q", got)
		}
	})
}

func TestConfigMerging(t *testing.T) {
	t.Run("YAMLConfigOnly", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		configContent := `
minor: false
major: false
output: my-custom-report.json
all: true
max_probe: 12
json: true
no_color: true
verbose: true
`
		if err := os.WriteFile("gomajor.yaml", []byte(configContent), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		cmd := NewRootCmd()
		if err := cmd.ParseFlags(nil); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}

		cfg, err := parseConfig(cmd)
		if err != nil {
			t.Fatalf("parseConfig: %v", err)
		}

		if cfg.Minor {
			t.Errorf("expected Minor to be false (from YAML), got true")
		}
		if cfg.Major {
			t.Errorf("expected Major to be false (from YAML), got true")
		}
		if cfg.OutputPath != "my-custom-report.json" {
			t.Errorf("expected OutputPath to be my-custom-report.json (from YAML), got %s", cfg.OutputPath)
		}
		if !cfg.CheckAll {
			t.Errorf("expected CheckAll to be true (from YAML), got false")
		}
		if cfg.MaxProbe != 12 {
			t.Errorf("expected MaxProbe to be 12 (from YAML), got %d", cfg.MaxProbe)
		}
		if !cfg.JSONOutput {
			t.Errorf("expected JSONOutput to be true (from YAML), got false")
		}
		if !cfg.NoColor {
			t.Errorf("expected NoColor to be true (from YAML), got false")
		}
		if !cfg.Verbose {
			t.Errorf("expected Verbose to be true (from YAML), got false")
		}
	})

	t.Run("CLIOverridesYAML", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		configContent := `
minor: false
major: false
output: my-custom-report.json
all: true
max_probe: 12
no_color: true
`
		if err := os.WriteFile("gomajor.yaml", []byte(configContent), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		cmd := NewRootCmd()
		// Override minor, output, all, max-probe, and no-color in CLI flags
		args := []string{"--minor=true", "--output=override.json", "--all=false", "--max-probe=7", "--no-color=false"}
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}

		cfg, err := parseConfig(cmd)
		if err != nil {
			t.Fatalf("parseConfig: %v", err)
		}

		if !cfg.Minor {
			t.Errorf("expected Minor to be true (CLI override), got false")
		}
		// major is not in args, so it should still be false from YAML
		if cfg.Major {
			t.Errorf("expected Major to be false (from YAML), got true")
		}
		if cfg.OutputPath != "override.json" {
			t.Errorf("expected OutputPath to be override.json (CLI override), got %s", cfg.OutputPath)
		}
		if cfg.CheckAll {
			t.Errorf("expected CheckAll to be false (CLI override), got true")
		}
		if cfg.MaxProbe != 7 {
			t.Errorf("expected MaxProbe to be 7 (CLI override), got %d", cfg.MaxProbe)
		}
		if cfg.NoColor {
			t.Errorf("expected NoColor to be false (CLI override), got true")
		}
	})

	t.Run("BothMinorAndMajorDisabled_Error", func(t *testing.T) {
		dir := t.TempDir()
		testutil.WriteModFile(t, dir, "module example.com/test\ngo 1.21\n")
		t.Chdir(dir)

		cmd := NewRootCmd()
		cmd.SetArgs([]string{"--minor=false", "--major=false"})
		err := cmd.Execute()
		if err == nil {
			t.Fatal("expected error when both minor and major are disabled, got nil")
		}
		if !strings.Contains(err.Error(), "cannot disable both minor and major checks") {
			t.Errorf("unexpected error message: %v", err)
		}
	})

	t.Run("FileFlagOverridesAutoConfig", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		configContent := `
local:
  - other/go.mod
`
		if err := os.WriteFile("gomajor.yaml", []byte(configContent), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		cmd := NewRootCmd()
		args := []string{"-f", "custom/go.mod"}
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}

		cfg, err := parseConfig(cmd)
		if err != nil {
			t.Fatalf("parseConfig: %v", err)
		}

		if cfg.ConfigPath != "" {
			t.Errorf("expected ConfigPath to be empty when -f is explicitly passed, got %q", cfg.ConfigPath)
		}
		if cfg.ModFilePath != "custom/go.mod" {
			t.Errorf("expected ModFilePath to be custom/go.mod, got %q", cfg.ModFilePath)
		}
		if !cfg.IsSingleMode() {
			t.Errorf("expected IsSingleMode to be true when -f is passed without explicit -c")
		}
	})

	t.Run("GithubFlagIgnoresAutoConfig", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		if err := os.WriteFile("gomajor.yaml", []byte("local:\n  - other/go.mod\ngithub:\n  - org/from-yaml\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		cfg := parseTestCmd(t, []string{"-g", "owner/repo"})
		if cfg.ConfigPath != "" {
			t.Errorf("expected ConfigPath to be empty when -g is passed, got %q", cfg.ConfigPath)
		}
		if len(cfg.LocalMods) != 0 {
			t.Errorf("expected LocalMods to be empty when -g overrides auto-config, got %v", cfg.LocalMods)
		}
		if !slices.Equal(cfg.GitHubRepos, []string{"owner/repo"}) {
			t.Errorf("GitHubRepos = %v, want [owner/repo]", cfg.GitHubRepos)
		}
	})

	t.Run("FileFlagCombinedWithConfigOrGithub_Error", func(t *testing.T) {
		for _, args := range [][]string{
			{"-f", "go.mod", "-c", "gomajor.yaml"},
			{"-f", "go.mod", "-g", "owner/repo"},
		} {
			cmd := NewRootCmd()
			if err := cmd.ParseFlags(args); err != nil {
				t.Fatalf("ParseFlags(%v): %v", args, err)
			}
			if _, err := parseConfig(cmd); err == nil {
				t.Errorf("expected error for mutually incompatible flags %v, got nil", args)
			}
		}
	})

	t.Run("UnknownYAMLField_Error", func(t *testing.T) {
		dir := t.TempDir()
		badConfig := filepath.Join(dir, "unknown.yaml")
		if err := os.WriteFile(badConfig, []byte("unknown_key: true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := NewRootCmd()
		if err := cmd.ParseFlags([]string{"-c", badConfig}); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}
		if _, err := parseConfig(cmd); err == nil {
			t.Error("expected error for unknown YAML field, got nil")
		}
	})

	t.Run("EmptyYAMLFile_OK", func(t *testing.T) {
		dir := t.TempDir()
		emptyConfig := filepath.Join(dir, "empty.yaml")
		if err := os.WriteFile(emptyConfig, []byte("# comment only\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := NewRootCmd()
		if err := cmd.ParseFlags([]string{"-c", emptyConfig}); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}
		if _, err := parseConfig(cmd); err != nil {
			t.Errorf("unexpected error for empty YAML file: %v", err)
		}
	})

	t.Run("InvalidMaxProbe_Error", func(t *testing.T) {
		for _, args := range [][]string{{"-m", "0"}, {"-m", "-2"}} {
			cmd := NewRootCmd()
			if err := cmd.ParseFlags(args); err != nil {
				t.Fatalf("ParseFlags(%v): %v", args, err)
			}
			if _, err := parseConfig(cmd); err == nil {
				t.Errorf("expected error for invalid max-probe %v, got nil", args)
			}
		}
	})

	t.Run("NonRegularConfigFile_Error", func(t *testing.T) {
		dir := t.TempDir()
		cmd := NewRootCmd()
		if err := cmd.ParseFlags([]string{"-c", dir}); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}
		if _, err := parseConfig(cmd); err == nil {
			t.Error("expected error when config path is a directory, got nil")
		}
	})

	t.Run("OversizedConfigFile_Error", func(t *testing.T) {
		dir := t.TempDir()
		bigConfig := filepath.Join(dir, "big.yaml")
		data := bytes.Repeat([]byte("#"), config.ConfigMaxBytes+1)
		if err := os.WriteFile(bigConfig, data, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := NewRootCmd()
		if err := cmd.ParseFlags([]string{"-c", bigConfig}); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}
		if _, err := parseConfig(cmd); err == nil {
			t.Error("expected error for oversized config file, got nil")
		}
	})

	t.Run("ExplicitNonExistentConfig_Error", func(t *testing.T) {
		cmd := NewRootCmd()
		args := []string{"-c", "does-not-exist.yaml"}
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}

		_, err := parseConfig(cmd)
		if err == nil {
			t.Error("expected error when explicit config file does not exist, got nil")
		}
	})

	t.Run("InvalidYAMLContent_Error", func(t *testing.T) {
		dir := t.TempDir()
		badConfig := filepath.Join(dir, "bad.yaml")
		if err := os.WriteFile(badConfig, []byte("local: [unclosed list"), 0o600); err != nil {
			t.Fatal(err)
		}

		cmd := NewRootCmd()
		args := []string{"-c", badConfig}
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}

		_, err := parseConfig(cmd)
		if err == nil {
			t.Error("expected error for malformed YAML config, got nil")
		}
	})

	t.Run("OutputFlag_DefaultNames", func(t *testing.T) {
		tests := []struct {
			name string
			args []string
			want string
		}{
			{"ShortWithEmpty", []string{"-o", ""}, "gomajor-report.yaml"},
			{"ShortWithEmptyAndJSON", []string{"-o", "", "--json"}, "gomajor-report.json"},
			{"ShortBare", []string{"-o"}, "gomajor-report.yaml"},
			{"ShortBareBeforeJSON", []string{"-o", "--json"}, "gomajor-report.json"},
			{"LongBare", []string{"--output"}, "gomajor-report.yaml"},
			{"LongBareBeforeJSON", []string{"--output", "--json"}, "gomajor-report.json"},
			{"ShortWithSpaceValue", []string{"-o", "custom.json"}, "custom.json"},
			{"LongWithSpaceValue", []string{"--output", "custom.yaml"}, "custom.yaml"},
			{"ShortWithEqualsValue", []string{"-o=custom.json"}, "custom.json"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				cfg := parseTestCmd(t, normalizeOutputArgs(tt.args))
				if cfg.OutputPath != tt.want {
					t.Errorf("args %v: OutputPath = %q, want %q", tt.args, cfg.OutputPath, tt.want)
				}
			})
		}
	})
}

func TestNormalizeOutputArgs(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"Nil", nil, []string{}},
		{"ShortBareEnd", []string{"-o"}, []string{"--output="}},
		{"LongBareEnd", []string{"--output"}, []string{"--output="}},
		{"ShortBeforeFlag", []string{"-o", "--json"}, []string{"--output=", "--json"}},
		{"LongBeforeFlag", []string{"--output", "-a"}, []string{"--output=", "-a"}},
		{"ShortWithValue", []string{"-o", "report.json"}, []string{"-o", "report.json"}},
		{"ShortWithEmpty", []string{"-o", ""}, []string{"-o", ""}},
		{"ValueNamedDashO", []string{"-f", "-o"}, []string{"-f", "-o"}},
		{"AfterDoubleDash", []string{"--", "-o"}, []string{"--", "-o"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeOutputArgs(tt.in)
			if !slices.Equal(got, tt.want) {
				t.Errorf("normalizeOutputArgs(%v) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestValidateConfigOutputPath(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{"ValidRelative", "report.json", false},
		{"ValidSubdir", "subdir/report.yaml", false},
		{"ValidDotSlash", "./reports/out.json", false},
		{"Absolute", "/etc/report.json", true},
		{"ParentTraversal", "../report.json", true},
		{"DeepTraversal", "a/../../report.json", true},
		{"DotDotDirect", "..", true},
	}

	if runtime.GOOS == "windows" {
		winTests := []struct {
			name    string
			path    string
			wantErr bool
		}{
			{"WindowsDriveAbsolute", `C:\report.json`, true},
			{"WindowsDriveRelative", `C:report.json`, true},
			{"WindowsRootRelative", `\report.json`, true},
		}
		tests = append(tests, winTests...)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateConfigOutputPath(tt.path)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateConfigOutputPath(%q) error = %v, wantErr = %v", tt.path, err, tt.wantErr)
			}
		})
	}
}

func TestRootCmd_SilenceErrors(t *testing.T) {
	cmd := NewRootCmd()
	if !cmd.SilenceErrors {
		t.Errorf("NewRootCmd() SilenceErrors = false, want true to prevent unsanitized error leaking")
	}
}
