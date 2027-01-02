// Command pack lists and verifies pinned release inputs and extracts the
// notices for the vendored crates. It is a build tool with no network code.
package main

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/apv022/raygent/internal/voice/phonon"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) == 3 && os.Args[1] == "notices" {
		if err := notices(os.Args[2]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) != 1 && !(len(os.Args) == 3 && os.Args[1] == "verify") {
		log.Fatal("usage: pack [verify VOICE_DIR | notices SOURCE_DIR]")
	}
	for _, file := range phonon.Bundle() {
		if len(os.Args) == 3 {
			if err := file.Verify(filepath.Join(os.Args[2], phonon.English)); err != nil {
				log.Fatal(err)
			}
			continue
		}
		repo, revision := "phonon-"+phonon.English, phonon.Checkpoints[0].Revision
		if strings.HasPrefix(file.Path, "voices/") {
			repo, revision = "phonon-voices", phonon.CatalogRevision
		}
		fmt.Printf("%s  %s/%s  https://huggingface.co/gradium/%s/resolve/%s/%s\n", file.Digest, phonon.English, file.Path, repo, revision, file.Path)
	}
}

func notices(dir string) error {
	b, err := os.ReadFile(filepath.Join(dir, "dependencies.tsv"))
	if err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		fmt.Printf("\n%s\n\n", line)
		name, _, _ := strings.Cut(line, "\t")
		if name == "pulp-wasm-simd-flag-0.1.0" {
			license, err := os.ReadFile(filepath.Join(dir, "pulp-wasm-simd-flag-LICENSE"))
			if err != nil {
				return err
			}
			fmt.Println(string(license))
		} else if err := crateNotices(filepath.Join(dir, "vendor", name+".crate")); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// Copy regular text to stdout only. Never extract archive paths to disk.
func crateNotices(filename string) error {
	f, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	r := tar.NewReader(gz)
	found := false
	for {
		h, err := r.Next()
		if err == io.EOF && found {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		base := strings.ToUpper(path.Base(h.Name))
		for _, prefix := range []string{"LICENSE", "LICENCE", "COPYING", "COPYRIGHT", "NOTICE"} {
			if strings.HasPrefix(base, prefix) {
				fmt.Println(h.Name)
				if _, err := io.Copy(os.Stdout, r); err != nil {
					return err
				}
				fmt.Println()
				found = true
				break
			}
		}
	}
}
