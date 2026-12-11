package storage

import (
	"mime"
	"path"
	"strings"
)

var types = map[string]string{
	".mp3":   "audio/mpeg",
	".m4a":   "audio/mp4",
	".ogg":   "audio/ogg",
	".oga":   "audio/ogg",
	".opus":  "audio/ogg",
	".wav":   "audio/wav",
	".flac":  "audio/flac",
	".weba":  "audio/webm",
	".mp4":   "video/mp4",
	".ogv":   "video/ogg",
	".webm":  "video/webm",
	".aac":   "audio/aac",
	".amr":   "audio/amr",
	".3gp":   "video/3gpp",
	".3g2":   "video/3gpp2",
	".mov":   "video/quicktime",
	".m4v":   "video/mp4",
	".mkv":   "video/x-matroska",
	".avi":   "video/x-msvideo",
	".heic":  "image/heic",
	".heif":  "image/heif",
	".aiff":  "audio/aiff",
	".au":    "audio/basic",
	".mid":   "audio/midi",
	".rar":   "application/vnd.rar",
	".ttf":   "font/ttf",
	".otf":   "font/otf",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

func TypeFor(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if t, ok := types[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

var extensions = map[string]string{
	"image/jpeg":    "jpg",
	"image/png":     "png",
	"image/gif":     "gif",
	"image/webp":    "webp",
	"image/bmp":     "bmp",
	"image/x-icon":  "ico",
	"image/avif":    "avif",
	"image/heic":    "heic",
	"image/heif":    "heif",
	"image/svg+xml": "svg",

	"audio/mpeg":  "mp3",
	"audio/mp3":   "mp3",
	"audio/mp4":   "m4a",
	"audio/x-m4a": "m4a",
	"audio/aac":   "aac",
	"audio/amr":   "amr",
	"audio/ogg":   "ogg",
	"audio/opus":  "opus",
	"audio/webm":  "weba",
	"audio/wav":   "wav",
	"audio/wave":  "wav",
	"audio/x-wav": "wav",
	"audio/flac":  "flac",
	"audio/aiff":  "aiff",
	"audio/basic": "au",
	"audio/midi":  "mid",

	"video/mp4":       "mp4",
	"video/3gpp":      "3gp",
	"video/3gpp2":     "3g2",
	"video/quicktime": "mov",
	"video/webm":      "webm",
	"video/ogg":       "ogv",
	"video/avi":       "avi",
	"video/x-msvideo": "avi",

	"application/pdf":               "pdf",
	"application/zip":               "zip",
	"application/gzip":              "gz",
	"application/x-gzip":            "gz",
	"application/vnd.rar":           "rar",
	"application/x-rar-compressed":  "rar",
	"application/wasm":              "wasm",
	"application/ogg":               "ogg",
	"application/json":              "json",
	"application/msword":            "doc",
	"application/vnd.ms-excel":      "xls",
	"application/vnd.ms-powerpoint": "ppt",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   "docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         "xlsx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": "pptx",

	"font/ttf":   "ttf",
	"font/otf":   "otf",
	"font/woff":  "woff",
	"font/woff2": "woff2",

	"text/plain": "txt",
	"text/csv":   "csv",
	"text/html":  "html",
	"text/xml":   "xml",
}

func ExtensionFor(contentType string) string {
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	return extensions[mt]
}

func contentType(key, name string) string {
	t := TypeFor(key)
	if t == "application/octet-stream" && name != "" {
		t = TypeFor(name)
	}
	return t
}

func inline(ctype string) bool {
	switch {
	case ctype == "image/svg+xml":
		return false
	case strings.HasPrefix(ctype, "image/"), strings.HasPrefix(ctype, "audio/"),
		strings.HasPrefix(ctype, "video/"), strings.HasPrefix(ctype, "font/"):
		return true
	}
	return ctype == "application/pdf"
}
