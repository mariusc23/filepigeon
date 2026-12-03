// Command build bundles web/src into web/dist. Run it from the web folder,
// as go generate does.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/mariusc23/filepigeon/web/internal/bundle"
)

func main() {
	watch := flag.Bool("watch", false, "rebuild when a file in src changes")
	flag.Parse()
	dir, err := filepath.Abs(".")
	if err != nil {
		fail(err)
	}
	if !*watch {
		files, err := bundle.Build(dir)
		if err != nil {
			fail(err)
		}
		if err := os.RemoveAll(filepath.Join(dir, "dist")); err != nil {
			fail(err)
		}
		for name, data := range files {
			path := filepath.Join(dir, "dist", filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				fail(err)
			}
			if err := os.WriteFile(path, data, 0o644); err != nil {
				fail(err)
			}
		}
		return
	}
	opts := bundle.Options(dir, true)
	opts.LogLevel = api.LogLevelInfo
	opts.Sourcemap = api.SourceMapInline
	ctx, cerr := api.Context(opts)
	if cerr != nil {
		fail(cerr)
	}
	if err := ctx.Watch(api.WatchOptions{}); err != nil {
		fail(err)
	}
	select {}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
