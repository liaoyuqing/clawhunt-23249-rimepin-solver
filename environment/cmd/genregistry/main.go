// Command genregistry materialises the fixed-seed benchmark registries.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"rimepin/internal/registry"
	"rimepin/internal/verify"
)

type manifestEntry struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Seed     int64  `json:"seed"`
	Bytes    int    `json:"bytes"`
	SHA256   string `json:"sha256"`
	Packages int    `json:"packages"`
	Versions int    `json:"versions"`
	Root     int    `json:"root"`
}

type manifest struct {
	Params  registry.Params `json:"params"`
	Entries []manifestEntry `json:"entries"`
}

func main() {
	seedsPath := flag.String("seeds", "bench/seeds.json", "seed description file")
	outDir := flag.String("out", "bench/instances", "output directory")
	flag.Parse()
	raw, err := os.ReadFile(*seedsPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read seeds:", err)
		os.Exit(1)
	}
	var sf registry.SeedFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		fmt.Fprintln(os.Stderr, "parse seeds:", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir:", err)
		os.Exit(1)
	}
	man := manifest{Params: sf.Params}
	for _, spec := range sf.Seeds {
		doc, sat, err := registry.Generate(sf.Params, spec)
		if err != nil {
			fmt.Fprintln(os.Stderr, "generate", spec.ID, ":", err)
			os.Exit(1)
		}
		if (spec.Kind == "sat") != sat {
			fmt.Fprintln(os.Stderr, "generator classification mismatch for", spec.ID)
			os.Exit(1)
		}
		packages, versions, root, err := verify.InputInfo(doc)
		if err != nil {
			fmt.Fprintln(os.Stderr, "independent parse of", spec.ID, "failed:", err)
			os.Exit(1)
		}
		sum := sha256.Sum256(doc)
		name := filepath.Join(*outDir, spec.ID+".json")
		if err := os.WriteFile(name, doc, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "write:", err)
			os.Exit(1)
		}
		man.Entries = append(man.Entries, manifestEntry{
			ID: spec.ID, Kind: spec.Kind, Seed: spec.Seed, Bytes: len(doc),
			SHA256: hex.EncodeToString(sum[:]), Packages: packages, Versions: versions, Root: root,
		})
		fmt.Printf("%s kind=%s seed=%d bytes=%d packages=%d versions=%d root=%d\n", spec.ID, spec.Kind, spec.Seed, len(doc), packages, versions, root)
	}
	mb, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "manifest:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(*outDir, "manifest.json"), append(mb, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write manifest:", err)
		os.Exit(1)
	}
}
