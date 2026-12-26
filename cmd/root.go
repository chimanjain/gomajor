package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/chimanjain/gomajor/internal/safefs"
	"github.com/chimanjain/gomajor/pkg/checker"
	"github.com/chimanjain/gomajor/pkg/config"
	"github.com/chimanjain/gomajor/pkg/format"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"
)

// Version is the current version of gomajor.
var Version = "v1.11.0"

func NewRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "gomajor",
		Version:       Version,
		SilenceErrors: true,
		Short:         "Checks for major version updates of Go modules",
		Long: `A tool that parses a go.mod file and checks the Go proxy 
to discover if there are newer major versions (e.g. v2 -> v3) 
available for your dependencies.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := parseConfig(cmd)
			if err != nil {
				return fmt.Errorf("error parsing configuration: %w", err)
			}

			if !cfg.Minor && !cfg.Major {
				return errors.New("cannot disable both minor and major checks; at least one must be enabled")
			}

			logLevel := slog.LevelInfo
			if cfg.Verbose {
				logLevel = slog.LevelDebug
			}
			errWriter := cmd.ErrOrStderr()
			var pw *progressWriter
			if errWriter == os.Stderr && isTerminalFile(os.Stderr) && !cfg.JSONOutput {
				pw = &progressWriter{w: errWriter}
				errWriter = pw
			}
			handler := slog.NewTextHandler(errWriter, &slog.HandlerOptions{
				Level: logLevel,
			})
			logger := slog.New(handler)

			// Build the client with the correct minor/major settings and logger.
			client := checker.DefaultClient(
				checker.WithDisableMinor(!cfg.Minor),
				checker.WithDisableMajor(!cfg.Major),
				checker.WithBaseContext(cmd.Context()),
				checker.WithLogger(logger),
			)

			rt := &Runtime{
				Config:           cfg,
				Client:           client,
				GitHubHTTPClient: client.HTTPClient,
				Out:              cmd.OutOrStdout(),
				Err:              cmd.ErrOrStderr(),
				Logger:           logger,
				progressOut:      pw,
			}

			return runChecker(cmd.Context(), rt, cfg.IsSingleMode())
		},
	}

	cmd.SetVersionTemplate("{{.Version}}\n")
	cmd.Flags().StringP("file", "f", "", "Path to the go.mod file (default: auto-detect in current directory)")
	cmd.Flags().IntP("max-probe", "m", 5, "Maximum number of subsequent major versions to probe for")
	cmd.Flags().BoolP("all", "a", false, "Check all dependencies, including indirect ones (by default only direct dependencies are checked)")
	cmd.Flags().Bool("json", false, "Output results in JSON format")
	cmd.Flags().Bool("no-color", false, "Disable color output")
	cmd.Flags().Bool("minor", true, "Check for minor updates within the current major version")
	cmd.Flags().Bool("major", true, "Check for major version upgrades")
	cmd.Flags().Bool("verbose", false, "Enable verbose/debug log output")
	cmd.Flags().StringP("config", "c", "", "Path to the YAML configuration file (default: auto-detects 'gomajor.yaml' in current directory)")
	cmd.Flags().StringP("output", "o", "", "Path to save results in YAML or JSON format (defaults to 'gomajor-report.yaml' or 'gomajor-report.json' if outputting to a file, otherwise printed to terminal)")
	cmd.Flags().StringSliceP("github", "g", nil, "Check GitHub repositories directly (comma or space-separated)")

	return cmd
}

func Execute() {
	err := func() error {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		cmd := NewRootCmd()
		cmd.SetArgs(normalizeOutputArgs(os.Args[1:]))
		return cmd.ExecuteContext(ctx)
	}()
	if err != nil {
		fmt.Fprintln(os.Stderr, format.SanitizeTerminalString(err.Error()))
		os.Exit(1)
	}
}

// normalizeOutputArgs rewrites bare -o / --output flags (at the end of args or
// immediately followed by another flag) to --output= so they trigger the
// default report filename without breaking space-separated "-o report.json",
// which pflag's NoOptDefVal would otherwise treat as a positional argument.
func normalizeOutputArgs(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i := 0; i < len(out); i++ {
		arg := out[i]
		if arg == "--" {
			break
		}
		switch arg {
		case "-f", "--file", "-m", "--max-probe", "-c", "--config", "-g", "--github":
			i++
		case "-o", "--output":
			if i+1 >= len(out) || (strings.HasPrefix(out[i+1], "-") && out[i+1] != "-") {
				out[i] = "--output="
			} else {
				i++
			}
		}
	}
	return out
}

func parseConfig(cmd *cobra.Command) (*config.Config, error) {
	configPath, _ := cmd.Flags().GetString("config")
	configExplicit := cmd.Flags().Changed("config")
	fileExplicit := cmd.Flags().Changed("file")
	githubExplicit := cmd.Flags().Changed("github")

	if fileExplicit && (configExplicit || githubExplicit) {
		return nil, errors.New("--file cannot be combined with --config or --github")
	}

	var data []byte
	var err error
	if !configExplicit && configPath == "" && !fileExplicit && !githubExplicit {
		data, err = safefs.ReadLimitedFile("gomajor.yaml", config.ConfigMaxBytes)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("reading config file gomajor.yaml: %w", err)
			}
			data = nil
		} else {
			configPath = "gomajor.yaml"
		}
	} else if configPath != "" {
		data, err = safefs.ReadLimitedFile(configPath, config.ConfigMaxBytes)
		if err != nil {
			return nil, fmt.Errorf("reading config file %s: %w", configPath, err)
		}
	}

	var fileYamlCfg config.YAMLConfig
	if configPath != "" {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&fileYamlCfg); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("parsing config file %s: %w", configPath, err)
		}
	}

	cfg := config.DefaultConfig()
	filePath, _ := cmd.Flags().GetString("file")
	cfg.ModFilePath = filePath
	cfg.ConfigPath = configPath

	// Strict config merging: CLI flag (explicitly set) > YAML file > Defaults
	cfg.CheckAll = mergeFlag(cmd, "all", fileYamlCfg.All, cmd.Flags().GetBool)
	cfg.JSONOutput = mergeFlag(cmd, "json", fileYamlCfg.JSON, cmd.Flags().GetBool)
	cfg.NoColor = mergeFlag(cmd, "no-color", fileYamlCfg.NoColor, cmd.Flags().GetBool)
	cfg.Verbose = mergeFlag(cmd, "verbose", fileYamlCfg.Verbose, cmd.Flags().GetBool)
	cfg.Minor = mergeFlag(cmd, "minor", fileYamlCfg.Minor, cmd.Flags().GetBool)
	cfg.Major = mergeFlag(cmd, "major", fileYamlCfg.Major, cmd.Flags().GetBool)

	cfg.MaxProbe = mergeFlag(cmd, "max-probe", fileYamlCfg.MaxProbe, cmd.Flags().GetInt)
	if cfg.MaxProbe < 1 {
		return nil, fmt.Errorf("invalid max-probe %d: must be at least 1", cfg.MaxProbe)
	}
	if cfg.MaxProbe > config.MaxAllowedMaxProbe {
		cfg.MaxProbe = config.MaxAllowedMaxProbe
	}

	switch {
	case cmd.Flags().Changed("output"):
		outVal, _ := cmd.Flags().GetString("output")
		cfg.OutputPath = outVal
		if cfg.OutputPath == "" {
			if cfg.JSONOutput {
				cfg.OutputPath = "gomajor-report.json"
			} else {
				cfg.OutputPath = "gomajor-report.yaml"
			}
		}
	case fileYamlCfg.Output != "":
		if err := validateConfigOutputPath(fileYamlCfg.Output); err != nil {
			return nil, fmt.Errorf("invalid output path in config file %s: %w", configPath, err)
		}
		cfg.OutputPath = fileYamlCfg.Output
	default:
		cfg.OutputPath = ""
	}

	cliGithub, _ := cmd.Flags().GetStringSlice("github")
	cfg.LocalMods = fileYamlCfg.Local
	cfg.GitHubRepos = append(cfg.GitHubRepos, fileYamlCfg.Github...)
	cfg.GitHubRepos = append(cfg.GitHubRepos, cliGithub...)

	return cfg, nil
}

func mergeFlag[T any](cmd *cobra.Command, flag string, fileVal *T, get func(string) (T, error)) T {
	if cmd.Flags().Changed(flag) || fileVal == nil {
		val, _ := get(flag)
		return val
	}
	return *fileVal
}

// validateConfigOutputPath validates that output paths specified in configuration
// files do not attempt path traversal or write to arbitrary absolute paths.
func validateConfigOutputPath(outPath string) error {
	clean := filepath.Clean(outPath)
	if filepath.IsAbs(clean) || filepath.VolumeName(clean) != "" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "\\") {
		return fmt.Errorf("absolute path %q is not allowed in config file; specify a relative path or use the CLI --output flag", outPath)
	}
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "..\\") {
		return fmt.Errorf("path traversal %q is not allowed in config file; output must reside within the workspace", outPath)
	}
	return nil
}

// resolveModFile returns the path to use for go.mod, auto-discovering it when
// the user did not explicitly pass --file. It checks the current working directory.
func resolveModFile() (string, error) {
	cwd, err := os.Getwd()
	if err == nil {
		candidate := filepath.Join(cwd, "go.mod")
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}

	return "", fmt.Errorf("no go.mod found in current directory (%s); use --file to specify a path", cwd)
}
