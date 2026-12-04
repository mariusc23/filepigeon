package config

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

func placeDir(name, home string) string {
	ids := map[string]*windows.KNOWNFOLDERID{
		"desktop": windows.FOLDERID_Desktop, "documents": windows.FOLDERID_Documents,
		"downloads": windows.FOLDERID_Downloads, "music": windows.FOLDERID_Music,
		"pictures": windows.FOLDERID_Pictures, "videos": windows.FOLDERID_Videos,
		"screenshots": windows.FOLDERID_Screenshots,
	}
	if id := ids[name]; id != nil {
		if dir, err := windows.KnownFolderPath(id, 0); err == nil {
			return dir
		}
	}
	if name == "screenshots" {
		return filepath.Join(home, "Pictures", "Screenshots")
	}
	return homeDir(name, home)
}
