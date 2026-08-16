// Command genversions regenerates the version consumers from versions.yaml — the
// single source of truth (BOM) for every pinned component. It writes the
// substrate Go consts (internal/engine/versions_gen.go) and rewrites the payload
// image tags across deploy/**. Run via `make versions`; `make versions-check`
// guards drift in CI by failing if a regen changes the tree.
//
// 2026-06-18: created so a release is bumped in ONE place (versions.yaml) instead
// of hand-editing Go consts in one module and image tags across YAML in another.
// Stdlib-only (no YAML dependency in the shipped modules) — the BOM is a flat
// `key: value` subset of YAML. Paths are repo-root-relative; the Makefile runs
// this from the repo root.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	bomPath        = "versions.yaml"
	versionsGoPath = "bootstrap/internal/engine/versions_gen.go"
	deployDir      = "deploy"
)

func main() {
	check := flag.Bool("check", false, "verify generated files are up to date with versions.yaml; exit non-zero if not (no writes)")
	flag.Parse()
	if err := run(*check); err != nil {
		fmt.Fprintln(os.Stderr, "genversions:", err)
		os.Exit(1)
	}
}

// run computes every generated file from the BOM, then either writes them
// (generate mode) or compares them to what's on disk (check mode). The check is
// independent of git state — it fails only when an on-disk file diverges from
// what versions.yaml would produce, so unrelated uncommitted edits don't trip it.
func run(check bool) error {
	data, err := os.ReadFile(bomPath)
	if err != nil {
		return err
	}
	bom, err := parseBOM(data)
	if err != nil {
		return err
	}
	// 2026-07-03 (KDD curated-artifact-registry): the BOM now carries the
	// supply-chain pins (image digests + artifact hashes) unmirror syncs and the
	// engine verifies; a gap would ship a mirror with an unverifiable hole, so
	// generation fails closed on an incomplete BOM.
	if err := validatePins(bom); err != nil {
		return err
	}

	// Compute desired contents: the substrate consts + every payload manifest the
	// image tags touch.
	want := map[string][]byte{}
	src, err := renderVersionsGo(bom)
	if err != nil {
		return err
	}
	formatted, err := format.Source([]byte(src))
	if err != nil {
		return fmt.Errorf("gofmt generated source: %w", err)
	}
	want[versionsGoPath] = formatted

	images, err := payloadImages(bom)
	if err != nil {
		return err
	}
	rewrites, err := computeDeployRewrites(deployDir, images)
	if err != nil {
		return err
	}
	for p, c := range rewrites {
		want[p] = c
	}

	if check {
		var stale []string
		for _, p := range sortedKeys(want) {
			got, err := os.ReadFile(p)
			if err != nil || !bytes.Equal(got, want[p]) {
				stale = append(stale, p)
			}
		}
		if len(stale) > 0 {
			return fmt.Errorf("stale (run `make versions` and commit): %s", strings.Join(stale, ", "))
		}
		return nil
	}

	for _, p := range sortedKeys(want) {
		if err := os.WriteFile(p, want[p], 0o644); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys(m map[string][]byte) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// parseBOM parses the flat `key: value` BOM (a YAML subset: one pin per line,
// `#` comments, optional surrounding quotes). Stdlib-only by design.
func parseBOM(data []byte) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	ln := 0
	for sc.Scan() {
		ln++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("versions.yaml:%d: expected `key: value`, got %q", ln, line)
		}
		key := strings.TrimSpace(k)
		// Strip a trailing `# comment`, then surrounding quotes/space. Values here
		// never contain '#', so this is safe for the BOM's fixed shape.
		val := v
		if c := strings.Index(val, "#"); c >= 0 {
			val = val[:c]
		}
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if key == "" || val == "" {
			return nil, fmt.Errorf("versions.yaml:%d: empty key or value: %q", ln, line)
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("versions.yaml:%d: duplicate key %q", ln, key)
		}
		out[key] = val
	}
	return out, sc.Err()
}

// digestRe / sha256Re pin the two hash grammars: an image digest is the
// registry form ("sha256:" + 64 hex), an artifact hash is bare 64-hex (what
// `sha256sum` prints/checks). 2026-07-03.
var (
	digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// requiredArtifacts are the non-image artifacts the install fetches (KDD
// 2026-07-03-curated-artifact-registry): the k3s binary + installer ride the
// mirror as OCI blobs; flatcar-install and cert-manager.yaml are vendored into
// the repo. Each needs its sha256 in the BOM so every consumer verifies.
var requiredArtifacts = []string{"k3s-bin", "k3s-installer", "flatcar-install", "cert-manager"}

// validatePins enforces the BOM's supply-chain invariants (2026-07-03, KDD
// curated-artifact-registry): every `<comp>.image` carries `<comp>.digest`
// (the manifest-list digest containerd verifies; unmirror refuses a sync when a
// tag no longer resolves to it), every `artifact.*.sha256` is 64-hex, the
// required artifact set + the hosted-mirror pre-fill + cert-manager version are
// present, and no digest floats without its image (a typo would otherwise pin
// nothing, silently).
func validatePins(bom map[string]string) error {
	for k, v := range bom {
		if comp, ok := strings.CutSuffix(k, ".image"); ok {
			d := bom[comp+".digest"]
			if d == "" {
				return fmt.Errorf("versions.yaml: %s (%s) has no %s.digest — resolve it (e.g. `unmirror pin`) so the mirror sync can enforce tag→digest", k, v, comp)
			}
			if !digestRe.MatchString(d) {
				return fmt.Errorf("versions.yaml: %s.digest %q is not sha256:<64 hex>", comp, d)
			}
		}
		if comp, ok := strings.CutSuffix(k, ".digest"); ok {
			if bom[comp+".image"] == "" {
				return fmt.Errorf("versions.yaml: %s has no matching %s.image (typo? a floating digest pins nothing)", k, comp)
			}
		}
		if name, ok := strings.CutSuffix(strings.TrimPrefix(k, "artifact."), ".sha256"); ok && strings.HasPrefix(k, "artifact.") {
			if !sha256Re.MatchString(v) {
				return fmt.Errorf("versions.yaml: artifact.%s.sha256 %q is not 64 hex chars", name, v)
			}
		}
	}
	for _, a := range requiredArtifacts {
		if bom["artifact."+a+".sha256"] == "" {
			return fmt.Errorf("versions.yaml: missing required key %q", "artifact."+a+".sha256")
		}
	}
	for _, k := range []string{"mirror.hosted", "cert-manager.version"} {
		if bom[k] == "" {
			return fmt.Errorf("versions.yaml: missing required key %q", k)
		}
	}
	return nil
}

// renderVersionsGo emits the generated engine consts from the substrate pins.
func renderVersionsGo(bom map[string]string) (string, error) {
	for _, k := range []string{"flatcar.version", "flatcar.channel", "k3s.version", "cert-manager.version", "mirror.hosted"} {
		if bom[k] == "" {
			return "", fmt.Errorf("versions.yaml: missing required key %q", k)
		}
	}
	var b strings.Builder
	b.WriteString("// Code generated by genversions from versions.yaml; DO NOT EDIT.\n")
	b.WriteString("// Bump the pins in versions.yaml, run `make versions`, commit the result.\n")
	b.WriteString("// versions.yaml is the single source of truth (BOM); this is one consumer.\n\n")
	b.WriteString("package engine\n\n")
	b.WriteString("const (\n")
	fmt.Fprintf(&b, "DefaultFlatcarVersion = %q\n", bom["flatcar.version"])
	fmt.Fprintf(&b, "DefaultFlatcarChannel = %q\n", bom["flatcar.channel"])
	fmt.Fprintf(&b, "DefaultK3sVersion = %q\n", bom["k3s.version"])
	// 2026-07-03 (KDD curated-artifact-registry): cert-manager version (was a
	// seededge.go const), the hosted-mirror pre-fill for the wizard's Advanced
	// artifact-source option, and the artifact hashes the engine verifies with
	// `sha256sum -c` after every mirror-blob fetch.
	fmt.Fprintf(&b, "DefaultCertManagerVersion = %q\n", bom["cert-manager.version"])
	fmt.Fprintf(&b, "HostedArtifactMirror = %q\n", bom["mirror.hosted"])
	fmt.Fprintf(&b, "ArtifactK3sBinSHA256 = %q\n", bom["artifact.k3s-bin.sha256"])
	fmt.Fprintf(&b, "ArtifactK3sInstallerSHA256 = %q\n", bom["artifact.k3s-installer.sha256"])
	fmt.Fprintf(&b, "ArtifactFlatcarInstallSHA256 = %q\n", bom["artifact.flatcar-install.sha256"])
	fmt.Fprintf(&b, "ArtifactCertManagerSHA256 = %q\n", bom["artifact.cert-manager.sha256"])
	b.WriteString(")\n")
	return b.String(), nil
}

// payloadImages maps each `<comp>.image` base to its `<comp>.tag` — the pins the
// deploy manifests are rewritten to.
func payloadImages(bom map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k, base := range bom {
		comp, ok := strings.CutSuffix(k, ".image")
		if !ok {
			continue
		}
		tag := bom[comp+".tag"]
		if tag == "" {
			return nil, fmt.Errorf("versions.yaml: %s.image has no matching %s.tag", comp, comp)
		}
		out[base] = tag
	}
	return out, nil
}

// rewriteImageLine rewrites an `image: <base>:<tag>` line when <base> is a known
// BOM image, preserving indentation and any trailing comment. The base is split
// on the LAST colon so a registry:port (e.g. the Flux-managed unplatformd image)
// is treated as part of the base and — being absent from the BOM — left untouched.
func rewriteImageLine(line string, images map[string]string) string {
	idx := strings.Index(line, "image:")
	if idx < 0 {
		return line
	}
	head := line[:idx+len("image:")]
	rest := line[idx+len("image:"):]
	value, comment := rest, ""
	if c := strings.Index(rest, "#"); c >= 0 {
		value, comment = rest[:c], rest[c:]
	}
	ref := strings.TrimSpace(value)
	li := strings.LastIndex(ref, ":")
	if li < 0 {
		return line // no tag to rewrite
	}
	base := ref[:li]
	tag, ok := images[base]
	if !ok {
		return line // not a BOM-managed image (e.g. unplatformd) — leave it
	}
	out := head + " " + base + ":" + tag
	if comment != "" {
		out += " " + strings.TrimSpace(comment)
	}
	return out
}

// computeDeployRewrites walks dir and returns, for each .yaml whose BOM-managed
// image tags would change, its desired full content. Files needing no change are
// omitted. Pure w.r.t. the filesystem except for the reads (no writes).
func computeDeployRewrites(dir string, images map[string]string) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := strings.Split(string(data), "\n")
		changed := false
		for i, l := range lines {
			if nl := rewriteImageLine(l, images); nl != l {
				lines[i] = nl
				changed = true
			}
		}
		if changed {
			out[path] = []byte(strings.Join(lines, "\n"))
		}
		return nil
	})
	return out, err
}
