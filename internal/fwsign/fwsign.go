// Package fwsign checks the detached signed manifests ("<asset>.sig") that BenchPod firmware
// releases publish next to bench_pod_stm32.bin and the blob-*.bin images. The format is fixed by
// benchpod-firmware docs/design/firmware-signing.md and tools/fwsign.py; the firmware's
// fw_sign.c gives the same result words.
//
// The CLI only reports what it finds: nothing here refuses an install.
//
// Manifest layout (128 bytes, little-endian):
//
//	 0  4 magic "BPSG"
//	 4  2 format (1)
//	 6  1 target: 0 firmware, 1 gw0, 2 gw1, 3 esp, 6 bridge, 7 gw2
//	 7  1 flags
//	 8  4 image size
//	12 32 SHA-256 of the image
//	44  4 asset version
//	48  4 release, packed major<<16|minor<<8|patch
//	52  2 fw_info layout (firmware only)
//	54  2 fw_info min_flash_kb (firmware only)
//	56  8 key_id: first 8 bytes of SHA-512(public key)
//	64 64 Ed25519 signature over Context || bytes 0..63
//
// Format 2 ("<asset>.sig2", 3,100 bytes) is the 128 bytes above with format = 2, followed by the
// post-quantum part (an 8-byte root key id and a two-level HSS signature, PQTailLen bytes). The pod checks both
// signatures; this package checks the Ed25519 head only and carries the rest along. An upload
// sends the head in ota_begin's sig and the post-quantum part as data right after the image.
package fwsign

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ManifestLen is the size of a .sig file, and of the head of a .sig2.
const ManifestLen = 128

// PQTailLen is the post-quantum part of a format 2 manifest (.sig2), after its 128-byte head.
const PQTailLen = 2972

// Manifest2Len is the size of a .sig2 file.
const Manifest2Len = ManifestLen + PQTailLen

const (
	signedLen = 64
	format1   = 1
	format2   = 2
	magic     = "BPSG"
)

// Context is prefixed to the signed bytes (the "\x00" ends the context string).
const Context = "benchpod-fw-sign:v1\x00"

// Result words, the same as the firmware and tools/fwsign.py.
const (
	ResultOK         = "ok"
	ResultNone       = "none"        // no .sig
	ResultFormat     = "format"      // wrong length, magic, format or target number
	ResultUnknownKey = "unknown-key" // signed by a key this host does not trust
	ResultSignature  = "signature"   // the Ed25519 signature does not verify
	ResultTarget     = "target"      // signed for another slot (a firmware manifest on a blob, ...)
	ResultImage      = "image"       // size or SHA-256 differ from the image
)

// Target numbers, as in the firmware's ota_target_t.
const (
	TargetFirmware uint8 = 0
	TargetGW0      uint8 = 1
	TargetGW1      uint8 = 2
	TargetESP      uint8 = 3
	TargetBridge   uint8 = 6 // the Wi-Fi bridge's firmware (4 and 5, ca and tls, are not signed)
	TargetGW2      uint8 = 7 // gateware image 2, the sensor emulation image (gateware v54+)
	// 8 is a Wi-Fi bridge's identity certificate, never an update.
	TargetXIP     uint8 = 9  // code the pod runs from its W25Q (blob-xip.bin, firmware 4.0.2+)
	TargetXIPProg uint8 = 10 // the chip-programming protocols (blob-xip_prog.bin, prog_flash)
	TargetXIPSeq  uint8 = 11 // the sequence compiler (blob-xip_seq.bin, the sequence command)
)

var targetNames = []string{"firmware", "gw0", "gw1", "esp", "", "", "bridge", "gw2", "", "xip", "xip_prog", "xip_seq"}

// TargetByName maps "firmware", "gw0", "gw1", "esp", "bridge", "gw2", "xip", "xip_prog", "xip_seq" to its number.
func TargetByName(name string) (uint8, bool) {
	for i, n := range targetNames {
		if n != "" && n == name {
			return uint8(i), true
		}
	}
	return 0, false
}

// TargetName is the name of a target number, "" if unknown.
func TargetName(t uint8) string {
	if int(t) < len(targetNames) {
		return targetNames[t]
	}
	return ""
}

// Manifest is a parsed .sig.
type Manifest struct {
	Target     uint8
	Flags      uint8
	Size       uint32
	SHA256     [32]byte
	Version    uint32
	Release    uint32 // packed major<<16|minor<<8|patch
	Layout     uint16
	MinFlashKB uint16
	KeyID      [8]byte
	Signature  [64]byte
	Format     uint16 // 1 (.sig) or 2 (.sig2)
	Raw        []byte // the 128-byte head as read: what ota_begin's sig carries
	PQTail     []byte // format 2: the post-quantum part (PQTailLen bytes), sent after the image
}

// Bytes is the whole manifest as published: the head, plus the post-quantum part for format 2.
func (m Manifest) Bytes() []byte {
	return append(append([]byte(nil), m.Raw...), m.PQTail...)
}

// ReleaseString is the release as "X.Y.Z".
func (m Manifest) ReleaseString() string { return UnpackVersion(m.Release) }

// KeyIDHex is the key_id in hex.
func (m Manifest) KeyIDHex() string { return hex.EncodeToString(m.KeyID[:]) }

// UnpackVersion turns a packed major<<16|minor<<8|patch into "X.Y.Z".
func UnpackVersion(v uint32) string {
	return fmt.Sprintf("%d.%d.%d", v>>16, (v>>8)&0xFF, v&0xFF)
}

// Parse reads a manifest: a 128-byte format 1 .sig or a 3,100-byte format 2 .sig2. It checks
// the length, magic, format and target number only.
func Parse(sig []byte) (Manifest, error) {
	var m Manifest
	if len(sig) != ManifestLen && len(sig) != Manifest2Len {
		return m, fmt.Errorf("manifest is %d bytes, want %d or %d", len(sig), ManifestLen, Manifest2Len)
	}
	if string(sig[:4]) != magic {
		return m, errors.New("bad magic")
	}
	m.Format = binary.LittleEndian.Uint16(sig[4:])
	switch {
	case m.Format == format1 && len(sig) == ManifestLen, m.Format == format2 && len(sig) == Manifest2Len:
	case m.Format == format1 || m.Format == format2:
		return m, fmt.Errorf("format %d manifest is %d bytes", m.Format, len(sig))
	default:
		return m, fmt.Errorf("unknown format %d", m.Format)
	}
	m.Target = sig[6]
	if TargetName(m.Target) == "" {
		return m, fmt.Errorf("unknown target %d", m.Target)
	}
	m.Flags = sig[7]
	m.Size = binary.LittleEndian.Uint32(sig[8:])
	copy(m.SHA256[:], sig[12:44])
	m.Version = binary.LittleEndian.Uint32(sig[44:])
	m.Release = binary.LittleEndian.Uint32(sig[48:])
	m.Layout = binary.LittleEndian.Uint16(sig[52:])
	m.MinFlashKB = binary.LittleEndian.Uint16(sig[54:])
	copy(m.KeyID[:], sig[56:64])
	copy(m.Signature[:], sig[64:ManifestLen])
	m.Raw = append([]byte(nil), sig[:ManifestLen]...)
	if m.Format == format2 {
		m.PQTail = append([]byte(nil), sig[ManifestLen:]...)
	}
	return m, nil
}

// Key is a trusted public key with a name for reports ("release-1", "dev").
type Key struct {
	Name   string
	Public ed25519.PublicKey
}

// ID is the key's key_id: the first 8 bytes of SHA-512(public key).
func (k Key) ID() [8]byte {
	sum := sha512.Sum512(k.Public)
	var id [8]byte
	copy(id[:], sum[:8])
	return id
}

// IDHex is the key_id in hex.
func (k Key) IDHex() string {
	id := k.ID()
	return hex.EncodeToString(id[:])
}

// Verify checks sig against image for target with keys. It returns the result word, the name
// of the key that matched ("" unless the signature verified) and the manifest (nil when it does
// not parse). The checks run in the firmware's order: format, unknown-key, signature, target,
// image.
func Verify(sig, image []byte, target uint8, keys []Key) (result, keyName string, m *Manifest) {
	parsed, err := Parse(sig)
	if err != nil {
		return ResultFormat, "", nil
	}
	m = &parsed
	var key *Key
	for i := range keys {
		if keys[i].ID() == parsed.KeyID && len(keys[i].Public) == ed25519.PublicKeySize {
			key = &keys[i]
			break
		}
	}
	if key == nil {
		return ResultUnknownKey, "", m
	}
	msg := append([]byte(Context), sig[:signedLen]...)
	if !ed25519.Verify(key.Public, msg, sig[signedLen:ManifestLen]) {
		return ResultSignature, "", m
	}
	if parsed.Target != target {
		return ResultTarget, key.Name, m
	}
	sum := sha256.Sum256(image)
	if int(parsed.Size) != len(image) || !bytes.Equal(parsed.SHA256[:], sum[:]) {
		return ResultImage, key.Name, m
	}
	return ResultOK, key.Name, m
}

// Release public keys, from benchpod-firmware stm32h563/keys/release-1.pub and release-2.pub
// (the firmware embeds the same two: the current key and an offline spare for rotation).
var releaseKeys = []struct{ name, hex string }{
	{"release-1", "3cf627d9ece2f574a1c1414deadb7291a91d87b2bb4c57e3ebf957c52a1178c7"},
	{"release-2", "660fe3d0c0edb30393c9a5f046b8222c62a20bbab66da8292b8318b5bc04a315"},
}

// ReleaseKeys are the keys release builds are signed with.
func ReleaseKeys() []Key {
	out := make([]Key, 0, len(releaseKeys))
	for _, k := range releaseKeys {
		pub, err := hex.DecodeString(k.hex)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			panic("fwsign: bad embedded key " + k.name)
		}
		out = append(out, Key{Name: k.name, Public: pub})
	}
	return out
}

// DevKeyPath is where `make dev-key` in benchpod-firmware leaves the developer signing key: the
// 32-byte Ed25519 seed as 64 hex characters. A var so tests can point it elsewhere.
var DevKeyPath = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "benchpod", "fw-signing-dev.key")
}

// DevKey reads the developer key, if there is one.
func DevKey() (Key, bool) {
	p := DevKeyPath()
	if p == "" {
		return Key{}, false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return Key{}, false
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return Key{}, false
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return Key{Name: "dev", Public: priv.Public().(ed25519.PublicKey)}, true
}

// TrustedKeys are the release keys plus the developer key when this host has one, so a
// developer's own builds check "ok" too.
func TrustedKeys() []Key {
	keys := ReleaseKeys()
	if k, ok := DevKey(); ok {
		keys = append(keys, k)
	}
	return keys
}

// Report is the outcome of checking one asset, for printing.
type Report struct {
	Result   string    // one of the Result* words
	KeyName  string    // the trusted key that matched ("release-1", "dev"), "" if none did
	Manifest *Manifest // nil for "none" and "format"
}

// Check verifies sig (nil = there is no .sig) against image for target with TrustedKeys.
func Check(sig, image []byte, target uint8) Report {
	if sig == nil {
		return Report{Result: ResultNone}
	}
	res, name, m := Verify(sig, image, target, TrustedKeys())
	return Report{Result: res, KeyName: name, Manifest: m}
}

// Detail describes the key and release for a report line: "release-1 key 9b5cc58445e62d88,
// release 3.6.0", or "key 0011223344556677" for a key this host does not trust. "" when the
// manifest did not parse.
func (r Report) Detail() string {
	if r.Manifest == nil {
		return ""
	}
	key := "key " + r.Manifest.KeyIDHex()
	if r.KeyName != "" {
		key = r.KeyName + " " + key
	}
	if r.Manifest.Release != 0 {
		key += ", release " + r.Manifest.ReleaseString()
	}
	if r.Manifest.Format == format2 {
		key += ", format 2: the pod checks its post-quantum part"
	}
	return key
}

// Forwardable reports whether the manifest is worth handing to the pod: it parses and nothing
// on this host proved it wrong. An "unknown-key" manifest still goes, since the pod may trust a
// key this host lacks (another developer's key, say).
func (r Report) Forwardable() bool {
	return r.Manifest != nil && (r.Result == ResultOK || r.Result == ResultUnknownKey)
}
