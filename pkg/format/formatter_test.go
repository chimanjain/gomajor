package format

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chimanjain/gomajor/internal/sanitize"
	"github.com/chimanjain/gomajor/pkg/model"
	"github.com/chimanjain/gomajor/pkg/source"
	"github.com/fatih/color"
)

func TestFormatter(t *testing.T) {
	t.Parallel()

	t.Run("PadWithLen", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			input string
			width int
			want  string
		}{
			{"hello", 10, "hello     "},
			{"hello", 3, "hello"},
			{color.GreenString("hi"), 5, color.GreenString("hi") + "   "},
			{"large", 150, "large" + strings.Repeat(" ", 145)},
		}

		for _, tt := range tests {
			got := padWithLen(tt.input, sanitize.VisualLen(tt.input), tt.width)
			if got != tt.want {
				t.Errorf("padWithLen(%q, %d) = %q, want %q", tt.input, tt.width, got, tt.want)
			}
		}
	})

	t.Run("BuildFormattedRow", func(t *testing.T) {
		t.Parallel()
		r := buildFormattedRow("github.com/foo/bar", "v1.0.0", "v1.1.0", true, "v2.0.0", "github.com/foo/bar/v2", true)
		row := r.cells[:]
		if len(row) != 5 {
			t.Fatalf("expected 5 columns, got %d", len(row))
		}
		if !strings.Contains(row[0], "github.com/foo/bar") {
			t.Errorf("expected module in row[0], got %s", row[0])
		}
		if row[1] != "v1.0.0" {
			t.Errorf("expected current version in row[1], got %s", row[1])
		}
		if !strings.Contains(row[2], "v1.1.0") {
			t.Errorf("expected minor version in row[2], got %s", row[2])
		}
		if !strings.Contains(row[3], "v2.0.0") {
			t.Errorf("expected major version in row[3], got %s", row[3])
		}
		if !strings.Contains(row[4], "github.com/foo/bar/v2") {
			t.Errorf("expected major path in row[4], got %s", row[4])
		}
	})

	t.Run("SanitizeTerminalString", func(t *testing.T) {
		t.Parallel()
		const input = "\x1b[2J\x1b[Hmalicious/pkg\a"
		const want = "malicious/pkg"
		if got := SanitizeTerminalString(input); got != want {
			t.Errorf("SanitizeTerminalString(%q) = %q, want %q", input, got, want)
		}
	})

	t.Run("RenderTable_Empty", func(_ *testing.T) {
		// Just ensure it doesn't panic
		renderTable(io.Discard, "", nil)
	})

	t.Run("RenderTable_Rows", func(t *testing.T) {
		t.Parallel()
		r := buildFormattedRow("mod", "v1.0.0", "v1.1.0", true, "v2.0.0", "mod/v2", true)

		var buf bytes.Buffer
		renderTable(&buf, "  ", []formattedRow{r})
		out := buf.String()

		if !strings.Contains(out, "MODULE") || !strings.Contains(out, "mod/v2") {
			t.Errorf("unexpected table output: %q", out)
		}
	})
}

func TestPrintMultiJsonResults(t *testing.T) {
	t.Parallel()
	results := []model.SourceResult{
		{
			Source:     "test-source",
			SourceType: source.Local,
			Dependencies: []model.DependencyInfo{
				{
					Module:             "github.com/foo/bar",
					CurrentVersion:     "v1.0.0",
					LatestMajorVersion: "v2.0.0",
					LatestMajorPath:    "github.com/foo/bar/v2",
					HasUpdate:          true,
				},
			},
		},
	}

	var buf bytes.Buffer
	err := PrintMultiJSONResults(&buf, results)
	if err != nil {
		t.Fatalf("PrintMultiJSONResults failed: %v", err)
	}

	var output YAMLOutput
	if err := json.Unmarshal(buf.Bytes(), &output); err != nil {
		t.Fatalf("failed to unmarshal stdout JSON output: %v", err)
	}

	if len(output.Results) != 1 || output.Results[0].Source != "test-source" {
		t.Errorf("unexpected output struct: %+v", output)
	}
}

func TestWriteReport_Success(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	outPath := filepath.Join(tmpDir, "subdir", "report.json")
	results := []model.SourceResult{
		{
			Source:     "test-source",
			SourceType: source.Local,
			Dependencies: []model.DependencyInfo{
				{
					Module:         "github.com/foo/bar",
					CurrentVersion: "v1.0.0",
				},
			},
		},
	}

	var buf bytes.Buffer
	if err := WriteReport(&buf, outPath, true, results); err != nil {
		t.Fatalf("WriteReport failed: %v", err)
	}

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("failed to read report: %v", err)
	}
	if !strings.Contains(string(data), "github.com/foo/bar") {
		t.Errorf("expected report to contain module, got: %s", string(data))
	}
}

func TestWriteReport_Symlink(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	targetFile := filepath.Join(tmpDir, "target.json")
	if err := os.WriteFile(targetFile, []byte("target"), 0o600); err != nil {
		t.Fatalf("failed to create target file: %v", err)
	}

	symlinkPath := filepath.Join(tmpDir, "symlink.json")
	if err := os.Symlink(targetFile, symlinkPath); err != nil {
		t.Skipf("skipping symlink test; symlink creation not supported: %v", err)
	}

	err := WriteReport(io.Discard, symlinkPath, true, nil)
	if err == nil {
		t.Error("WriteReport should fail when target is a symlink")
	} else if !strings.Contains(err.Error(), "refusing to write report to symlink") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestWriteReport_SymlinkParentDirBlocked(t *testing.T) {
	outsideDir := t.TempDir()
	workDir := t.TempDir()

	symlinkDir := filepath.Join(workDir, "escape")
	if err := os.Symlink(outsideDir, symlinkDir); err != nil {
		t.Skipf("skipping symlink test; symlink creation not supported: %v", err)
	}

	t.Chdir(workDir)
	if err := WriteReport(io.Discard, filepath.Join("escape", "report.json"), true, nil); err == nil {
		t.Error("WriteReport should fail when relative parent directory is a symlink escaping workspace")
	}
}

func TestWriteReport_Errors(t *testing.T) {
	t.Parallel()
	t.Run("InvalidDirectory", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		// Create a regular file and then try to use it as a directory parent
		blockingFile := filepath.Join(tmpDir, "blocking")
		if err := os.WriteFile(blockingFile, []byte("file"), 0o600); err != nil {
			t.Fatal(err)
		}
		badPath := filepath.Join(blockingFile, "subdir", "report.json")

		err := WriteReport(io.Discard, badPath, true, nil)
		if err == nil {
			t.Error("expected error when directory creation fails, got nil")
		}
	})
}

func TestPrintAnalysisHeader(t *testing.T) {
	t.Parallel()
	t.Run("NilWriter", func(_ *testing.T) {
		// Should not panic on nil writer
		PrintAnalysisHeader(nil, 5, false, "go.mod")
	})

	t.Run("DirectDependencies", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		PrintAnalysisHeader(&buf, 10, false, "go.mod")
		out := buf.String()
		if !strings.Contains(out, "Analyzing 10 direct dependencies") {
			t.Errorf("unexpected output: %s", out)
		}
		if !strings.Contains(out, "go.mod") {
			t.Errorf("expected path in output: %s", out)
		}
	})

	t.Run("AllDependencies", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		PrintAnalysisHeader(&buf, 20, true, "sub/go.mod")
		out := buf.String()
		if !strings.Contains(out, "Analyzing 20 dependencies (direct and indirect)") {
			t.Errorf("unexpected output: %s", out)
		}
	})
}

func TestPrintTextResults(t *testing.T) {
	t.Parallel()
	t.Run("SingleMode_EmptyResults", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		PrintTextResults(&buf, nil, true, false)
		if buf.Len() != 0 {
			t.Errorf("expected empty output, got: %q", buf.String())
		}
	})

	t.Run("SingleMode_ZeroDependencies", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		results := []model.SourceResult{
			{
				Source:       "go.mod",
				SourceType:   source.Local,
				Dependencies: nil,
			},
		}
		PrintTextResults(&buf, results, true, false)
		if !strings.Contains(buf.String(), "No matching dependencies found in go.mod") {
			t.Errorf("unexpected output: %q", buf.String())
		}
	})

	t.Run("SingleMode_AllUpToDate_MinorEnabled", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		results := []model.SourceResult{
			{
				Source:     "go.mod",
				SourceType: source.Local,
				Dependencies: []model.DependencyInfo{
					{
						Module:         "github.com/foo/bar",
						CurrentVersion: "v1.0.0",
						HasUpdate:      false,
						HasMinorUpdate: false,
					},
				},
			},
		}
		PrintTextResults(&buf, results, true, false)
		if !strings.Contains(buf.String(), "All checked dependencies are up to date") {
			t.Errorf("unexpected output: %q", buf.String())
		}
	})

	t.Run("SingleMode_AllUpToDate_MinorDisabled", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		results := []model.SourceResult{
			{
				Source:     "go.mod",
				SourceType: source.Local,
				Dependencies: []model.DependencyInfo{
					{
						Module:         "github.com/foo/bar",
						CurrentVersion: "v1.0.0",
						HasUpdate:      false,
						HasMinorUpdate: false,
					},
				},
			},
		}
		PrintTextResults(&buf, results, true, true)
		if !strings.Contains(buf.String(), "All checked dependencies are on their latest major versions") {
			t.Errorf("unexpected output: %q", buf.String())
		}
	})

	t.Run("SingleMode_WithUpdates", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		results := []model.SourceResult{
			{
				Source:     "go.mod",
				SourceType: source.Local,
				Dependencies: []model.DependencyInfo{
					{
						Module:             "github.com/foo/bar/v2",
						CurrentVersion:     "v2.0.0",
						LatestMajorVersion: "v3.0.0",
						LatestMajorPath:    "github.com/foo/bar/v3",
						HasUpdate:          true,
						LatestMinorVersion: "v2.1.0",
						HasMinorUpdate:     true,
					},
				},
			},
		}
		PrintTextResults(&buf, results, true, false)
		out := buf.String()
		if !strings.Contains(out, "MODULE") || !strings.Contains(out, "github.com/foo/bar") {
			t.Errorf("unexpected output: %q", out)
		}
	})

	t.Run("MultiMode_MultipleSources", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		results := []model.SourceResult{
			{
				Source:       "local/go.mod",
				SourceType:   source.Local,
				Dependencies: nil,
			},
			{
				Source:     "https://github.com/owner/repo",
				SourceType: source.GitHub,
				Dependencies: []model.DependencyInfo{
					{
						Module:             "github.com/foo/baz",
						CurrentVersion:     "v1.0.0",
						LatestMajorVersion: "v2.0.0",
						LatestMajorPath:    "github.com/foo/baz/v2",
						HasUpdate:          true,
					},
				},
			},
		}
		PrintTextResults(&buf, results, false, false)
		out := buf.String()
		if !strings.Contains(out, "local/go.mod") || !strings.Contains(out, "No matching dependencies found.") {
			t.Errorf("expected local source with no deps in output: %q", out)
		}
		if !strings.Contains(out, "github.com/owner/repo") || !strings.Contains(out, "github.com/foo/baz") {
			t.Errorf("expected github source with updates in output: %q", out)
		}
	})
}

func TestNoColorOptionSuppressesANSI(t *testing.T) {
	// Mutates global color.NoColor, so this test must not run in parallel.
	origNoColor := color.NoColor
	color.NoColor = false
	defer func() { color.NoColor = origNoColor }()

	var buf bytes.Buffer
	results := []model.SourceResult{
		{
			Source:     "go.mod",
			SourceType: source.Local,
			Dependencies: []model.DependencyInfo{
				{
					Module:             "github.com/foo/bar",
					CurrentVersion:     "v1.0.0",
					LatestMajorVersion: "v2.0.0",
					LatestMajorPath:    "github.com/foo/bar/v2",
					HasUpdate:          true,
					LatestMinorVersion: "v1.2.0",
					HasMinorUpdate:     true,
				},
			},
		},
	}
	PrintAnalysisHeaderWithOptions(&buf, 1, false, "go.mod", true)
	PrintTextResultsWithOptions(&buf, results, TextOptions{SingleMode: true, NoColor: true})
	if strings.Contains(buf.String(), "\x1b[") {
		t.Errorf("expected no ANSI escape sequences with NoColor=true, got: %q", buf.String())
	}
	if color.NoColor {
		t.Error("expected global color.NoColor to remain unchanged")
	}
}

func BenchmarkSanitizeAndVisualLen_CleanASCII(b *testing.B) {
	s := "github.com/gin-gonic/gin/v2"
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		_, _ = sanitize.AndVisualLen(s)
	}
}

func BenchmarkPadWithLen(b *testing.B) {
	s := "github.com/foo/bar"
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		_ = padWithLen(s, 18, 40)
	}
}

func TestSanitizeAndVisualLen(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantStr   string
		wantWidth int
	}{
		{"CleanASCII", "github.com/foo/bar", "github.com/foo/bar", 18},
		{"ANSIEscape", "\x1b[31;1mhello\x1b[0m", "hello", 5},
		{"ControlChars", "foo\r\nbar\a", "foobar", 6},
		{"WideUnicode", "👋 Go", "👋 Go", 5},
		{"BiDiStripped", "abc\u202Edef", "abcdef", 6},
		{"Empty", "", "", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotStr, gotWidth := sanitize.AndVisualLen(tt.input)
			if gotStr != tt.wantStr || gotWidth != tt.wantWidth {
				t.Errorf("sanitize.AndVisualLen(%q) = (%q, %d), want (%q, %d)",
					tt.input, gotStr, gotWidth, tt.wantStr, tt.wantWidth)
			}
		})
	}
}
