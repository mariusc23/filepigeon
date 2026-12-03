package core

import (
	"context"
	"errors"
)

var ErrUnclassified = errors.New("unclassified")

type Classification struct {
	Category string
	Name     string
	Reason   string
}

type Classifier interface {
	Classify(ctx context.Context, f File) (Classification, error)
}

type Chain []Classifier

func (c Chain) Classify(ctx context.Context, f File) (Classification, error) {
	for _, cl := range c {
		res, err := cl.Classify(ctx, f)
		if errors.Is(err, ErrUnclassified) {
			continue
		}
		return res, err
	}
	return Classification{}, ErrUnclassified
}

var DefaultCategories = []string{
	"Archives",
	"Audio",
	"Code",
	"Documents",
	"Images",
	"Installers",
	"Spreadsheets",
	"Video",
}

type ExtensionRules map[string]string

var DefaultExtensionRules = ExtensionRules{
	".7z": "Archives", ".gz": "Archives", ".rar": "Archives", ".tar": "Archives", ".tgz": "Archives", ".zip": "Archives",
	".aac": "Audio", ".flac": "Audio", ".m4a": "Audio", ".mp3": "Audio", ".ogg": "Audio", ".wav": "Audio",
	".go": "Code", ".js": "Code", ".py": "Code", ".rs": "Code", ".sh": "Code", ".ts": "Code",
	".doc": "Documents", ".docx": "Documents", ".epub": "Documents", ".md": "Documents", ".pages": "Documents", ".pdf": "Documents", ".rtf": "Documents", ".txt": "Documents",
	".gif": "Images", ".heic": "Images", ".jpeg": "Images", ".jpg": "Images", ".png": "Images", ".svg": "Images", ".webp": "Images",
	".appimage": "Installers", ".deb": "Installers", ".dmg": "Installers", ".pkg": "Installers", ".rpm": "Installers",
	".csv": "Spreadsheets", ".numbers": "Spreadsheets", ".xls": "Spreadsheets", ".xlsx": "Spreadsheets",
	".avi": "Video", ".m4v": "Video", ".mkv": "Video", ".mov": "Video", ".mp4": "Video", ".webm": "Video",
}

func (r ExtensionRules) Classify(_ context.Context, f File) (Classification, error) {
	ext := f.Ext()
	if c, ok := r[ext]; ok {
		return Classification{Category: c, Reason: "extension " + ext}, nil
	}
	return Classification{}, ErrUnclassified
}
