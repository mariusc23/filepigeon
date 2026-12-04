package config

import (
	"os"
	osuser "os/user"
	"path/filepath"
)

func placeDir(name, home string) string {
	switch name {
	case "volumes":
		user := os.Getenv("USER")
		if u, err := osuser.Current(); user == "" && err == nil {
			user = u.Username
		}
		for _, dir := range []string{"/run/media/" + user, "/media/" + user} {
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				return dir
			}
		}
		return "/media/" + user
	case "screenshots":
		return filepath.Join(placeDir("pictures", home), "Screenshots")
	}
	conf := os.Getenv("XDG_CONFIG_HOME")
	if conf == "" {
		conf = filepath.Join(home, ".config")
	}
	if data, err := os.ReadFile(filepath.Join(conf, "user-dirs.dirs")); err == nil {
		if dir := userDirs(data, home)[name]; dir != "" {
			return dir
		}
	}
	return homeDir(name, home)
}
