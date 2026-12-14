package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/embeddedci-com/benchpod-cli/internal/fwsign"
	"github.com/embeddedci-com/benchpod-cli/internal/serialconsole"
)

// Firmware releases publish a signed manifest, `<asset>.sig`, next to bench_pod_stm32.bin and
// each blob-*.bin (benchpod-firmware docs/design/firmware-signing.md). For now the CLI only
// reports on it: it checks the signature, prints the result and hands the manifest to firmware
// that understands it, but it never refuses a flash or an install because of it.

// readSig reads the .sig that goes with name in src. Without one it returns nil and why, for
// the "none" line.
func readSig(ctx context.Context, src blobSource, name string) ([]byte, string) {
	return readSigFile(ctx, src, name+".sig")
}

// readSigFile reads sigName (a .sig or .sig2) in src. Without it, nil and why.
func readSigFile(ctx context.Context, src blobSource, sigName string) ([]byte, string) {
	if isHTTPURL(src.base) {
		body, err := httpGet(ctx, strings.TrimRight(src.base, "/")+"/"+sigName)
		if err != nil {
			if strings.Contains(err.Error(), "HTTP 404") {
				return nil, "this release is not signed"
			}
			return nil, fmt.Sprintf("could not fetch %s: %v", sigName, err)
		}
		defer body.Close()
		raw, err := io.ReadAll(io.LimitReader(body, 4096))
		if err != nil {
			return nil, fmt.Sprintf("could not fetch %s: %v", sigName, err)
		}
		return raw, ""
	}
	raw, err := os.ReadFile(filepath.Join(src.base, sigName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "no " + sigName + " next to it"
		}
		return nil, fmt.Sprintf("could not read %s: %v", sigName, err)
	}
	return raw, ""
}

// signatureLine is the one line that reports a check: "signature: ok (release-1 key ...)",
// "signature: none (why)" or "warning: signature check failed (why); <anyway>".
func signatureLine(r fwsign.Report, noneWhy, anyway string) string {
	switch r.Result {
	case fwsign.ResultOK:
		return "signature: ok (" + r.Detail() + ")"
	case fwsign.ResultNone:
		return "signature: none (" + noneWhy + ")"
	}
	why := r.Result
	if d := r.Detail(); d != "" {
		why += ", " + d
	}
	return "warning: signature check failed (" + why + "); " + anyway
}

// checkFirmwareSignature checks the image about to be flashed against the .sig next to where it
// came from (a local file or a download URL) and prints the result. Report only.
func checkFirmwareSignature(ctx context.Context, location, file string) fwsign.Report {
	image, err := os.ReadFile(file)
	if err != nil {
		return fwsign.Report{Result: fwsign.ResultNone}
	}
	src, name := sigSourceOf(location)
	sig, why := readSig(ctx, src, name)
	r := fwsign.Check(sig, image, fwsign.TargetFirmware)
	if r.Manifest != nil && r.Manifest.Format != 1 {
		r = fwsign.Report{Result: fwsign.ResultFormat} // a .sig2 renamed .sig: not for format 1 pods
	}
	fmt.Fprintln(os.Stderr, "flash-self: "+signatureLine(r, why, "flashing anyway"))
	return r
}

// checkFirmwareSig2 checks the format 2 manifest (.sig2) next to the image, for a pod that takes
// format 2 (feature ota_sig_format2). It returns the whole .sig2 to send, or nil when there is
// none or this host found it wrong: then the .sig goes as before. Releases publish a .sig2 only
// once they are signed with a post-quantum key, so a missing one says nothing.
func checkFirmwareSig2(ctx context.Context, location, file string) []byte {
	image, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	src, name := sigSourceOf(location)
	sig, _ := readSigFile(ctx, src, name+".sig2")
	if sig == nil {
		return nil
	}
	r := fwsign.Check(sig, image, fwsign.TargetFirmware)
	if r.Manifest != nil && r.Manifest.Format != 2 {
		r = fwsign.Report{Result: fwsign.ResultFormat}
	}
	if !r.Forwardable() {
		fmt.Fprintln(os.Stderr, "flash-self: "+strings.Replace(signatureLine(r, "", "sending the .sig instead"), "signature", ".sig2 signature", 1))
		return nil
	}
	fmt.Fprintln(os.Stderr, "flash-self: .sig2 "+signatureLine(r, "", ""))
	return r.Manifest.Bytes()
}

// errSig2Only is the refusal for an image that has only a .sig2 going to a pod that takes only
// format 1: the .sig2 cannot go (its format field is under the signature), and dropping it would
// install the image unsigned.
func errSig2Only(name string) error {
	return fmt.Errorf("%s has a .sig2 but no .sig, and this pod's firmware takes only the .sig (format 1 signatures): "+
		"put %s.sig next to it, or update the pod's firmware to one that takes .sig2 first", name, name)
}

// hasOnlySig2 says whether name in src has a .sig2 and no .sig.
func hasOnlySig2(ctx context.Context, src blobSource, name string) bool {
	if sig, _ := readSigFile(ctx, src, name+".sig"); sig != nil {
		return false
	}
	sig2, _ := readSigFile(ctx, src, name+".sig2")
	return sig2 != nil
}

// splitManifest is a manifest for ota_begin's sig (the 128-byte head; nil when there is none)
// and, for format 2, the post-quantum part that follows the image in the data stream.
func splitManifest(manifest []byte) (head, tail []byte) {
	switch len(manifest) {
	case fwsign.ManifestLen:
		return manifest, nil
	case fwsign.Manifest2Len:
		return manifest[:fwsign.ManifestLen], manifest[fwsign.ManifestLen:]
	}
	return nil, nil
}

// sigSourceOf splits a firmware location (a path or URL) into its directory and file name.
func sigSourceOf(location string) (blobSource, string) {
	if isHTTPURL(location) {
		i := strings.LastIndex(location, "/")
		return blobSource{base: location[:i]}, location[i+1:]
	}
	return blobSource{base: filepath.Dir(location)}, filepath.Base(location)
}

// checkBlobSignature checks one blob before it is installed and prints the result. It returns
// the manifest to hand to the pod: nil when there is none or this host found it wrong. With
// format2 (the pod has ota_sig_format2) a good .sig2 wins over the .sig; bridge images stay
// format 1 (the bridge checks its manifest itself).
func checkBlobSignature(ctx context.Context, src blobSource, e blobEntry, data []byte, format2 bool) []byte {
	target, ok := fwsign.TargetByName(e.Name)
	if !ok {
		return nil
	}
	if format2 && target != fwsign.TargetBridge {
		if sig2, _ := readSigFile(ctx, src, e.File+".sig2"); sig2 != nil {
			r := fwsign.Check(sig2, data, target)
			if r.Forwardable() && r.Manifest.Format == 2 {
				fmt.Fprintln(os.Stderr, "blobs: "+e.Name+" .sig2 "+signatureLine(r, "", ""))
				return r.Manifest.Bytes()
			}
			fmt.Fprintln(os.Stderr, "blobs: warning: "+e.Name+" .sig2 is not usable ("+r.Result+"); sending the .sig instead")
		}
	}
	sig, why := readSig(ctx, src, e.File)
	r := fwsign.Check(sig, data, target)
	line := signatureLine(r, why, "installing anyway")
	if strings.HasPrefix(line, "warning: ") {
		line = "warning: " + e.Name + " " + strings.TrimPrefix(line, "warning: ")
	} else {
		line = e.Name + " " + line
	}
	fmt.Fprintln(os.Stderr, "blobs: "+line)
	if !r.Forwardable() || r.Manifest.Format != 1 {
		return nil
	}
	return r.Manifest.Raw
}

// podSigLine reports what the pod made of a signed upload, "" when there is nothing to say.
func podSigLine(rep serialconsole.SigReport) string {
	if !rep.Supported || rep.Result == "" {
		return ""
	}
	s := "pod signature check: " + rep.Result
	if rep.KeyID != "" {
		s += " (key " + rep.KeyID + ")"
	}
	return s
}

// Check the exact bytes we will send. The pod checks the extra format-2 tail.
func requireBlobRelease(e blobEntry, sig, data []byte, release string) error {
	target, known := fwsign.TargetByName(e.Name)
	result, _, m := fwsign.Verify(sig, data, target, fwsign.ReleaseKeys())
	if !known || target == fwsign.TargetFirmware || result != fwsign.ResultOK || m == nil ||
		int(m.Version) != e.Version || m.ReleaseString() != release {
		return fmt.Errorf("refusing %s: expected release-signed blob for %s, version %d (signature: %s)", e.Name, release, e.Version, result)
	}
	return nil
}
