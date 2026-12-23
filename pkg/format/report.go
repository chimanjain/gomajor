package format

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/chimanjain/gomajor/pkg/model"
	"go.yaml.in/yaml/v4"
)

// YAMLOutput defines the structured schema for the saved YAML output.
type YAMLOutput struct {
	Results []model.SourceResult `yaml:"results" json:"results"`
}

// WriteReport serializes results to cleanPath as JSON or YAML and writes atomically to disk.
func WriteReport(w io.Writer, outputPath string, isJSON bool, results []model.SourceResult) error {
	cleanPath := filepath.Clean(outputPath)

	outputData := YAMLOutput{Results: results}
	formatName := "YAML"
	data, err := yaml.Marshal(outputData)
	if isJSON {
		formatName = "JSON"
		data, err = json.MarshalIndent(outputData, "", "  ")
	}

	if err == nil {
		err = safeWriteReportFile(cleanPath, data)
	}
	if err != nil {
		return fmt.Errorf("failed to write %s output: %w", formatName, err)
	}
	fmt.Fprintf(w, "Results written to %s file: %s\n", formatName, cleanPath)
	return nil
}

// PrintMultiJSONResults serializes results as indented JSON to the provided writer.
func PrintMultiJSONResults(w io.Writer, results []model.SourceResult) error {
	outputData := YAMLOutput{Results: results}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(outputData)
}

func openReportDirRoot(cleanPath string) (*os.Root, error) {
	dir := filepath.Dir(cleanPath)
	if filepath.IsAbs(cleanPath) {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
		return os.OpenRoot(dir)
	}

	cwdRoot, err := os.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = cwdRoot.Close() }()

	if dir != "." {
		if err := cwdRoot.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
	}
	return cwdRoot.OpenRoot(dir)
}

func randomTempReportName() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return ".gomajor-report-" + hex.EncodeToString(b[:]) + ".tmp", nil
}

func safeWriteReportFile(cleanPath string, data []byte) error {
	dirRoot, err := openReportDirRoot(cleanPath)
	if err != nil {
		return err
	}
	defer func() { _ = dirRoot.Close() }()

	base := filepath.Base(cleanPath)
	if fi, err := dirRoot.Lstat(base); err == nil && (fi.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("refusing to write report to symlink: %s", cleanPath)
	}

	tmpName, err := randomTempReportName()
	if err != nil {
		return err
	}
	tmpFile, err := dirRoot.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		_ = dirRoot.Remove(tmpName)
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	// Double check before atomic rename to ensure target wasn't replaced with symlink
	if fi, err := dirRoot.Lstat(base); err == nil && (fi.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("refusing to write report to symlink: %s", cleanPath)
	}

	err = dirRoot.Rename(tmpName, base)
	if err != nil && runtime.GOOS == "windows" {
		_ = dirRoot.Remove(base)
		err = dirRoot.Rename(tmpName, base)
	}
	return err
}
