// 2026-06-18: tests for the version-BOM generator. The parse + render + line
// rewrite are pure functions so the codegen is exercised without touching disk.
package main

import "testing"

const sampleBOM = `# comment
flatcar.version: 4593.2.3
flatcar.channel: stable
k3s.version: v1.36.1+k3s1
cert-manager.version: v1.20.2
mirror.hosted: https://r.unplatform.dev

postgres.image: postgres
postgres.tag: "18.4"
postgres.digest: sha256:4aabea78cf39b90e834caf3af7d602a18565f6fe2508705c8d01aa63245c2e20
forgejo-runner.image: data.forgejo.org/forgejo/runner
forgejo-runner.tag: "12.10.2"
forgejo-runner.digest: sha256:379b324d6942824b7487706c0a06be4d63e546c17b62bece4ae18c74364a8fae

artifact.k3s-bin.sha256: a443db3fe9820cd93617ae67e4386d87c1514c1e96ceb30f4c2791c39065653c
artifact.k3s-installer.sha256: d264d4d43f7c5a27b44de0075513fb22dfb02d0b7cd33ba7a3838cb822f4729c
artifact.flatcar-install.sha256: 3ab8520d7f93a2b1ce43b37a419020103b1c07dcdae9d5110001507caf054722
artifact.cert-manager.sha256: 1ce11cae912adecc69e6bb623435fafc9ed21505f9efff98bd71d7b80f01db1f
`

func TestParseBOM(t *testing.T) {
	bom, err := parseBOM([]byte(sampleBOM))
	if err != nil {
		t.Fatalf("parseBOM: %v", err)
	}
	want := map[string]string{
		"flatcar.version":      "4593.2.3",
		"flatcar.channel":      "stable",
		"k3s.version":          "v1.36.1+k3s1",
		"postgres.image":       "postgres",
		"postgres.tag":         "18.4",
		"forgejo-runner.image": "data.forgejo.org/forgejo/runner",
		"forgejo-runner.tag":   "12.10.2",
	}
	for k, v := range want {
		if bom[k] != v {
			t.Errorf("bom[%q] = %q, want %q", k, bom[k], v)
		}
	}
}

func TestParseBOMRejectsBadLine(t *testing.T) {
	if _, err := parseBOM([]byte("this has no colon\n")); err == nil {
		t.Error("expected error on a malformed line")
	}
}

func TestRenderVersionsGo(t *testing.T) {
	bom, _ := parseBOM([]byte(sampleBOM))
	src, err := renderVersionsGo(bom)
	if err != nil {
		t.Fatalf("renderVersionsGo: %v", err)
	}
	for _, want := range []string{
		"package engine",
		"DO NOT EDIT",
		`DefaultFlatcarVersion = "4593.2.3"`,
		`DefaultFlatcarChannel = "stable"`,
		`DefaultK3sVersion`, // value follows; alignment is gofmt's job
		`"v1.36.1+k3s1"`,
		// 2026-07-03 (KDD curated-artifact-registry): cert-manager joins the BOM,
		// the hosted-mirror pre-fill + artifact hashes become engine consts.
		`DefaultCertManagerVersion`,
		`"v1.20.2"`,
		`HostedArtifactMirror`,
		`"https://r.unplatform.dev"`,
		`ArtifactK3sBinSHA256`,
		`"a443db3fe9820cd93617ae67e4386d87c1514c1e96ceb30f4c2791c39065653c"`,
		`ArtifactK3sInstallerSHA256`,
		`ArtifactFlatcarInstallSHA256`,
		`ArtifactCertManagerSHA256`,
	} {
		if !contains(src, want) {
			t.Errorf("generated source missing %q:\n%s", want, src)
		}
	}
}

// 2026-07-03: the BOM's supply-chain invariants (KDD curated-artifact-registry).
// Every image pin must carry its manifest-list digest (what containerd verifies;
// what unmirror enforces at sync time), every artifact hash must be sha256 hex,
// and the required artifact set must be present — a gap here would ship a mirror
// with an unverifiable hole, so genversions fails closed.
func TestValidatePins(t *testing.T) {
	ok, _ := parseBOM([]byte(sampleBOM))
	if err := validatePins(ok); err != nil {
		t.Fatalf("validatePins on a complete BOM: %v", err)
	}

	cases := []struct{ name, drop, add string }{
		{"image without digest", "postgres.digest", ""},
		{"malformed digest", "postgres.digest", "postgres.digest: sha256:short"},
		{"digest missing sha256 prefix", "postgres.digest", "postgres.digest: 4aabea78cf39b90e834caf3af7d602a18565f6fe2508705c8d01aa63245c2e20"},
		{"missing required artifact", "artifact.k3s-bin.sha256", ""},
		{"malformed artifact hash", "artifact.k3s-bin.sha256", "artifact.k3s-bin.sha256: nothex"},
		{"digest without image", "", "orphan.digest: sha256:4aabea78cf39b90e834caf3af7d602a18565f6fe2508705c8d01aa63245c2e20"},
		{"missing hosted mirror", "mirror.hosted", ""},
		{"missing cert-manager version", "cert-manager.version", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bom := map[string]string{}
			for k, v := range ok {
				if k != c.drop {
					bom[k] = v
				}
			}
			if c.add != "" {
				k, v, _ := cut(c.add, ": ")
				bom[k] = v
			}
			if err := validatePins(bom); err == nil {
				t.Errorf("validatePins accepted a BOM with %s", c.name)
			}
		})
	}
}

func cut(s, sep string) (string, string, bool) {
	for i := 0; i+len(sep) <= len(s); i++ {
		if s[i:i+len(sep)] == sep {
			return s[:i], s[i+len(sep):], true
		}
	}
	return s, "", false
}

func TestRewriteImageLine(t *testing.T) {
	images := map[string]string{
		"postgres":                        "18.4",
		"data.forgejo.org/forgejo/runner": "12.10.2",
		"docker":                          "28-dind",
	}
	cases := []struct{ in, want string }{
		{"          image: postgres:17.9", "          image: postgres:18.4"},
		{"          image: data.forgejo.org/forgejo/runner:11.1.0", "          image: data.forgejo.org/forgejo/runner:12.10.2"},
		{"          image: docker:27-dind", "          image: docker:28-dind"},
		// Flux-managed image (registry:port + tag, base not in BOM) must be untouched:
		{`          image: forgejo.platform.svc:3000/unplatform/unplatformd:abc # {"$imagepolicy": "x"}`, `          image: forgejo.platform.svc:3000/unplatform/unplatformd:abc # {"$imagepolicy": "x"}`},
		// non-image line untouched:
		{"          name: postgres", "          name: postgres"},
	}
	for _, c := range cases {
		if got := rewriteImageLine(c.in, images); got != c.want {
			t.Errorf("rewriteImageLine(%q)\n  got  %q\n  want %q", c.in, got, c.want)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
