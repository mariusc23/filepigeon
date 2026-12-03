package bundle

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

func Options(webDir string, write bool) api.BuildOptions {
	return api.BuildOptions{
		AbsWorkingDir:     webDir,
		EntryPoints:       []string{"src/app.tsx", "src/index.html"},
		Outdir:            "dist",
		Bundle:            true,
		Write:             write,
		Format:            api.FormatESModule,
		Target:            api.ES2023,
		Loader:            map[string]api.Loader{".html": api.LoaderCopy, ".woff2": api.LoaderFile},
		AssetNames:        "fonts/[name]-[hash]",
		MinifySyntax:      true,
		MinifyWhitespace:  true,
		MinifyIdentifiers: true,
		LogLevel:          api.LogLevelWarning,
	}
}

func Build(webDir string) (map[string][]byte, error) {
	res := api.Build(Options(webDir, false))
	if err := errs(res.Errors); err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	dist := filepath.Join(webDir, "dist")
	for _, f := range res.OutputFiles {
		rel, err := filepath.Rel(dist, f.Path)
		if err != nil {
			return nil, err
		}
		out[filepath.ToSlash(rel)] = f.Contents
	}
	return out, nil
}

func errs(msgs []api.Message) error {
	if len(msgs) == 0 {
		return nil
	}
	lines := api.FormatMessages(msgs, api.FormatMessagesOptions{Kind: api.ErrorMessage})
	return errors.New(strings.Join(lines, ""))
}
