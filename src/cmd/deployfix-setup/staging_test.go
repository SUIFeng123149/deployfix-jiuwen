package main

import (
	"path/filepath"
	"testing"
)

func TestPayloadStagingBaseUsesDriveOfInstallRoot(t *testing.T) {
	root := t.TempDir()
	want := filepath.VolumeName(filepath.Clean(root)) + string(filepath.Separator)
	if want == string(filepath.Separator) {
		t.Skip("drive-letter semantics are Windows-only")
	}
	got := payloadStagingBase(root, nil)
	if got != want {
		t.Fatalf("payload staging drive = %q, want %q", got, want)
	}
}

func TestPayloadStagingBaseUsesDeployFixHomeDrive(t *testing.T) {
	root := t.TempDir()
	want := filepath.VolumeName(filepath.Clean(root)) + string(filepath.Separator)
	if want == string(filepath.Separator) {
		t.Skip("drive-letter semantics are Windows-only")
	}
	got := payloadStagingBase("", []string{"DEPLOYFIX_HOME=" + filepath.Join(root, "data")})
	if got != want {
		t.Fatalf("payload staging drive = %q, want %q", got, want)
	}
}

func TestPayloadStagingBaseFallsBackToSystemTemp(t *testing.T) {
	if got := payloadStagingBase("", nil); got != "" {
		t.Fatalf("payload staging base = %q, want system temp", got)
	}
}
