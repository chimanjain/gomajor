package cmd

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/chimanjain/gomajor/pkg/checker"
	"github.com/chimanjain/gomajor/pkg/config"
	"github.com/chimanjain/gomajor/pkg/engine"
	"github.com/chimanjain/gomajor/pkg/format"
	"github.com/chimanjain/gomajor/pkg/model"
	"github.com/chimanjain/gomajor/pkg/source"
	"github.com/fatih/color"
	"github.com/mattn/go-isatty"
)

const jsonExt = ".json"

// Runtime holds the parsed configuration and runtime dependencies (I/O, logger, HTTP clients).
type Runtime struct {
	Config           *config.Config
	Client           checker.ModChecker
	GitHubHTTPClient *http.Client
	Out              io.Writer
	Err              io.Writer
	Logger           *slog.Logger
	OnProgress       func(completed, total int)
	progressOut      *progressWriter
}

type progressWriter struct {
	mu     sync.Mutex
	w      io.Writer
	active bool
}

func (p *progressWriter) clearLocked() {
	if p.active {
		_, _ = io.WriteString(p.w, "\r\033[K")
		p.active = false
	}
}

func (p *progressWriter) clear() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clearLocked()
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clearLocked()
	return p.w.Write(b)
}

func (p *progressWriter) update(line string, done bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = io.WriteString(p.w, line)
	p.active = !done
}

func isTerminalFile(f *os.File) bool {
	return f != nil && isatty.IsTerminal(f.Fd())
}

func runChecker(ctx context.Context, rt *Runtime, singleMode bool) error {
	if rt.Config == nil {
		rt.Config = config.DefaultConfig()
	}
	if rt.Out == nil {
		rt.Out = io.Discard
	}
	if rt.Err == nil {
		rt.Err = io.Discard
	}
	if rt.Client != nil {
		defer rt.Client.Close()
	}

	// GitHub repo normalisation and deduplication is handled inside
	// engine.RunMultiSources via normalizeSources. Pass raw values through.

	if rt.Err == os.Stderr && isTerminalFile(os.Stderr) && !rt.Config.JSONOutput && rt.OnProgress == nil {
		pw := rt.progressOut
		if pw == nil {
			pw = &progressWriter{w: rt.Err}
		}
		defer pw.clear()
		prefixColor := color.New(color.FgHiBlack)
		if rt.Config.NoColor {
			prefixColor.DisableColor()
		}
		prefix := prefixColor.Sprint("Checking dependencies...")
		rt.OnProgress = func(completed, total int) {
			done := completed == total
			line := fmt.Sprintf("\r%s [%d/%d]", prefix, completed, total)
			if done {
				line += "\n"
			}
			pw.update(line, done)
		}
	}

	eng := engine.New(engine.Options{
		Client:           rt.Client,
		GitHubHTTPClient: rt.GitHubHTTPClient,
		MaxProbe:         rt.Config.MaxProbe,
		CheckAll:         rt.Config.CheckAll,
		Logger:           rt.Logger,
		OnProgress:       rt.OnProgress,
	})

	var results []model.SourceResult
	var err error
	if singleMode {
		path := rt.Config.ModFilePath
		if path == "" {
			if path, err = resolveModFile(); err != nil {
				return err
			}
		}
		var parsed source.ParsedSource
		if parsed, err = source.ParseLocalMod(path); err != nil {
			return err
		}
		if !rt.Config.JSONOutput && rt.Config.OutputPath == "" {
			count := 0
			for _, req := range parsed.Reqs {
				if rt.Config.CheckAll || !req.Indirect {
					count++
				}
			}
			format.PrintAnalysisHeaderWithOptions(rt.Out, count, rt.Config.CheckAll, path, rt.Config.NoColor)
		}
		results, err = eng.RunParsedSources(ctx, []source.ParsedSource{parsed})
	} else {
		results, err = eng.RunMultiSources(ctx, config.YAMLConfig{
			Local:  rt.Config.LocalMods,
			Github: rt.Config.GitHubRepos,
		})
	}
	if err != nil {
		return err
	}

	return writeOutput(rt, results, singleMode)
}

func writeOutput(rt *Runtime, results []model.SourceResult, singleMode bool) error {
	outputPath := rt.Config.OutputPath
	isJSON := rt.Config.JSONOutput || strings.ToLower(filepath.Ext(outputPath)) == jsonExt

	if outputPath != "" {
		return format.WriteReport(rt.Out, outputPath, isJSON, results)
	}

	if rt.Config.JSONOutput {
		return format.PrintMultiJSONResults(rt.Out, results)
	}

	// Use rt.Config.Minor directly: the client was constructed with the correct
	// WithDisableMinor option, so rt.Config.Minor is the single source of truth.
	format.PrintTextResultsWithOptions(rt.Out, results, format.TextOptions{
		SingleMode:   singleMode,
		DisableMinor: !rt.Config.Minor,
		NoColor:      rt.Config.NoColor,
	})
	return nil
}
