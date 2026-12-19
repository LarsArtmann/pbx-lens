package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	errorfamily "github.com/larsartmann/go-error-family"
)

// Recordings browser: the tree the PBX writes under the recordings root
// (call WAVs, inbound fax TIFFs, agent transcripts) as a directory listing
// plus a Range-capable file route, behind the lens's own login. The per-call
// route (/calls/{kind}/{id}/recording) serves one call's audio by call
// identity; this surface browses the same tree by name, which is how an
// operator reaches the files no call view points at.

const (
	recordingsRoutePath  = "/recordings"
	recordingsFilePrefix = recordingsRoutePath + "/file/"

	// recordingsCacheControl keeps a streamed file in the browser's private
	// cache for an hour: the bytes are personal data, so no shared cache may
	// ever answer them, and a file under the tree is immutable once written.
	recordingsCacheControl = "private, max-age=3600"
)

// recordingsContentType pins the browser-facing type of a recorded file by
// extension. Audio types are spelled out (Go's mime table reads the host's
// /etc/mime.types, so ".wav" is only "audio/wav" when that file says so);
// text-like sources render inline instead of downloading, so an operator
// can read a transcript or a CDR-adjacent JSON file in place. known is
// false for extensions the stack does not write.
func recordingsContentType(name string) (string, bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".wav":
		return "audio/wav", true
	case ".mp3":
		return "audio/mpeg", true
	case ".ogg":
		return "audio/ogg", true
	case ".m4a":
		return "audio/mp4", true
	case ".flac":
		return "audio/flac", true
	case ".tif", ".tiff":
		return "image/tiff", true
	case ".json", ".jsonl", ".txt", ".csv", ".md":
		return "text/plain; charset=utf-8", true
	default:
		return "", false
	}
}

// recordingsEntry is one row of a listing: a subdirectory link or a file
// link, with the facts the table shows.
type recordingsEntry struct {
	Name    string
	Rel     string // slash-separated, relative to the recordings root
	IsDir   bool
	Size    int64
	ModTime time.Time
}

// recordingsListing is one directory of the recordings tree.
type recordingsListing struct {
	// Path is the listed directory, "" at the root.
	Path string
	// Dirs and Files are name-sorted; dot-prefixed names are not listed.
	Dirs  []recordingsEntry
	Files []recordingsEntry
}

// recordingsBrowser is the listing page: the root, or the ?d= subdirectory.
func (s *server) recordingsBrowser(w http.ResponseWriter, r *http.Request) {
	if !s.recordingsWired(w) {
		return
	}

	listing, found, err := s.listRecordings(r.URL.Query().Get("d"))
	if !found {
		http.NotFound(w, r)

		return
	}

	if err != nil {
		s.writeIndexError(w, r, err, http.StatusServiceUnavailable, "reading the recordings directory failed", false)

		return
	}

	render(w, r, recordingsRoute(nonce(r), csrfToken(r), s.authEnabled, listing))
}

// listRecordings reads one directory of the tree. found is false for a path
// that is not a directory under the root (unsafe, missing, or a plain
// file); a read failure past that is an infrastructure error.
func (s *server) listRecordings(dir string) (recordingsListing, bool, error) {
	path, ok := s.resolveRecordingsPath(dir)
	if !ok {
		return recordingsListing{}, false, nil
	}

	info, err := os.Stat(path)
	listed := err == nil && info.IsDir()

	if !listed {
		return recordingsListing{}, false, nil
	}

	entries, err := os.ReadDir(path)
	if err != nil {
		return recordingsListing{}, false, errorfamily.WrapInfrastructure(
			err,
			"lens.web.recordings_read",
			"reading a recordings directory failed",
		)
	}

	listing := recordingsListing{Path: dir}

	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			// The tree is live: a file can vanish between ReadDir and Info.
			// It is simply not listed; nothing is invented about it.
			continue
		}

		row := recordingsEntry{
			Name:    name,
			Rel:     recordingsRel(dir, name),
			IsDir:   entry.IsDir(),
			ModTime: info.ModTime(),
		}

		if !row.IsDir {
			row.Size = info.Size()
		}

		if row.IsDir {
			listing.Dirs = append(listing.Dirs, row)
		} else {
			listing.Files = append(listing.Files, row)
		}
	}

	return listing, true, nil
}

// recordingsFile streams one file of the tree. http.ServeFile provides the
// single-range 206 answers a browser seeks with, the 416 for a range the
// file cannot satisfy, and Last-Modified revalidation.
func (s *server) recordingsFile(w http.ResponseWriter, r *http.Request) {
	if !s.recordingsWired(w) {
		return
	}

	path, ok := s.resolveRecordingsPath(r.PathValue("path"))
	if !ok {
		http.NotFound(w, r)

		return
	}

	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)

		return
	}

	if contentType, known := recordingsContentType(info.Name()); known {
		w.Header().Set("Content-Type", contentType)
	}

	w.Header().Set("Cache-Control", recordingsCacheControl)

	http.ServeFile(w, r, path)
}

// recordingsWired answers the "browsing is off" response itself and
// reports false when the recordings root is not configured: a disabled
// source says so with a 503, never a silent 404.
func (s *server) recordingsWired(w http.ResponseWriter) bool {
	if s.recordings.RecordingsDir != "" {
		return true
	}

	http.Error(w, "recordings browsing is off: restart serve with -recordings-dir", http.StatusServiceUnavailable)

	return false
}

// resolveRecordingsPath maps a slash-separated relative path under the
// recordings root to a real path. The root itself (an empty rel) is the
// listing's start. Anything else must be local (not absolute, no escaping
// ".."), must exist, and must still sit under the root once every symlink
// is resolved, a link inside the tree that points outside resolves outside
// and is refused. A refusal and a missing entry are the same answer, so the
// browser is no oracle for what exists beyond the tree.
func (s *server) resolveRecordingsPath(rel string) (string, bool) {
	if s.recordings.RecordingsDir == "" || !isPlainRelativePath(rel) {
		return "", false
	}

	root, err := filepath.EvalSymlinks(s.recordings.RecordingsDir)
	if err != nil {
		return "", false
	}

	if rel == "" {
		return root, true
	}

	candidate, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}

	inside, err := filepath.Rel(root, candidate)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", false
	}

	return candidate, true
}

// isPlainRelativePath reports whether rel is empty (the root) or a slash-
// separated run of plain names: no empty, "." or ".." component, no
// absolute path, no NUL byte.
func isPlainRelativePath(rel string) bool {
	if rel == "" {
		return true
	}

	if filepath.IsAbs(rel) || strings.ContainsRune(rel, 0) || !filepath.IsLocal(rel) {
		return false
	}

	for part := range strings.SplitSeq(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}

	return true
}

// recordingsRel is the slash-separated path of name inside dir.
func recordingsRel(dir, name string) string {
	if dir == "" {
		return name
	}

	return strings.TrimSuffix(dir, "/") + "/" + name
}

// recordingsFileType is the served Content-Type of a file name ("" = the
// net/http default, deduced from the extension or the first bytes).
func recordingsFileType(name string) string {
	contentType, known := recordingsContentType(name)
	if !known {
		return ""
	}

	return contentType
}

// recordingsIsAudio reports whether a file name is a format the page can
// play inline.
func recordingsIsAudio(name string) bool {
	return strings.HasPrefix(recordingsFileType(name), "audio/")
}
