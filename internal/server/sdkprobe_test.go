package server

import (
	"path/filepath"
	"testing"
)

func TestProbeEmulatorPrefersMarker(t *testing.T) {
	sdkRoot := t.TempDir()
	writeMarker(t, sdkRoot, "emulator", "36.5.11")
	writeFile(t, filepath.Join(sdkRoot, "emulator", "package.xml"), googlePackageXML("35", "1", "0"))

	if got := probeEmulator(sdkRoot); got != (probeResult{Installed: true, Version: "36.5.11"}) {
		t.Fatalf("probeEmulator = %+v, want the marker revision 36.5.11", got)
	}
}

func TestProbeEmulatorReadsGoogleProbe(t *testing.T) {
	sdkRoot := t.TempDir()
	writeFile(t, filepath.Join(sdkRoot, "emulator", "package.xml"), googlePackageXML("36", "5", "11"))

	if got := probeEmulator(sdkRoot); got != (probeResult{Installed: true, Version: "36.5.11"}) {
		t.Fatalf("probeEmulator = %+v, want 36.5.11 from package.xml", got)
	}
}

func TestProbeEmulatorFallsBackToSourceProperties(t *testing.T) {
	sdkRoot := t.TempDir()
	writeFile(t, filepath.Join(sdkRoot, "emulator", "source.properties"), "Pkg.UserSrc=false\nPkg.Revision=36.5.11\n")

	if got := probeEmulator(sdkRoot); got != (probeResult{Installed: true, Version: "36.5.11"}) {
		t.Fatalf("probeEmulator = %+v, want 36.5.11 from source.properties", got)
	}
}

func TestProbeEmulatorIgnoresPackageXMLWithoutRevision(t *testing.T) {
	sdkRoot := t.TempDir()
	writeFile(t, filepath.Join(sdkRoot, "emulator", "package.xml"), `<repository><localPackage path="emulator"/></repository>`)

	if got := probeEmulator(sdkRoot); got.Installed {
		t.Fatalf("probeEmulator = %+v, want not installed", got)
	}
}

func TestProbeNothingInstalled(t *testing.T) {
	sdkRoot := t.TempDir()
	if got := probeEmulator(sdkRoot); got != (probeResult{}) {
		t.Fatalf("probeEmulator on empty SDK = %+v, want zero value", got)
	}
	if got := probePlatformTools(sdkRoot); got != (probeResult{}) {
		t.Fatalf("probePlatformTools on empty SDK = %+v, want zero value", got)
	}
}

func TestProbePlatformToolsMarkerThenGoogleFile(t *testing.T) {
	marked := t.TempDir()
	writeMarker(t, marked, "platform-tools", "37.0.1")
	if got := probePlatformTools(marked); got != (probeResult{Installed: true, Version: "37.0.1"}) {
		t.Fatalf("marker: probePlatformTools = %+v, want 37.0.1", got)
	}

	google := t.TempDir()
	writeFile(t, filepath.Join(google, "platform-tools", "source.properties"), "Pkg.Revision=37.0.0\n")
	if got := probePlatformTools(google); got != (probeResult{Installed: true, Version: "37.0.0"}) {
		t.Fatalf("google file: probePlatformTools = %+v, want 37.0.0", got)
	}
}

func TestScanLocalImagesFindsEveryVariant(t *testing.T) {
	sdkRoot := t.TempDir()
	// Installed by DroidYard, a variant that is not Play Store.
	writeMarker(t, sdkRoot, "system-images;android-34;google_apis;x86_64", "9")
	// Installed by Google's sdkmanager, Play Store variant.
	writeFile(t, filepath.Join(sdkRoot, "system-images", "android-35", "google_apis_playstore", "arm64-v8a", "source.properties"),
		"Pkg.Revision=9\nAndroidVersion.ApiLevel=35\n")
	// Scratch folder left by an interrupted install: must not count.
	writeFile(t, filepath.Join(sdkRoot, "system-images", "android-36", "google_apis", "arm64-v8a.tmp-123", "source.properties"), "x")
	// Not an API level folder: must not count.
	writeFile(t, filepath.Join(sdkRoot, "system-images", "android-VanillaIceCream", "google_apis", "arm64-v8a", "source.properties"), "x")

	got := scanLocalImages(sdkRoot)
	if len(got) != 2 {
		t.Fatalf("scanLocalImages found %d images, want 2: %+v", len(got), got)
	}
	if got[0].ID != "system-images;android-34;google_apis;x86_64" || got[0].APILevel != 34 || got[0].Variant != "google_apis" || got[0].ABI != "x86_64" {
		t.Errorf("first image = %+v", got[0])
	}
	if got[1].ID != "system-images;android-35;google_apis_playstore;arm64-v8a" || got[1].APILevel != 35 || got[1].Variant != "google_apis_playstore" {
		t.Errorf("second image = %+v", got[1])
	}
}
