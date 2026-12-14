package api

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// maxPhotoBytes caps an uploaded reward photo.
const maxPhotoBytes = 3 << 20

var (
	slugRx  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	photoRx = regexp.MustCompile(`^[0-9]+-[0-9]+\.(jpg|png)$`)
)

// photoExts maps a detected image format to the file extension used on disk.
var photoExts = map[string]string{"image/jpeg": ".jpg", "image/png": ".png"}

// handleRewardPhoto stores a JPEG or PNG photo for a reward. Each upload
// gets a new file name, so the public URL changes and can be cached forever.
func (a *api) handleRewardPhoto(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "validation", "Некорректный идентификатор награды.")
		return
	}
	p := current(r)
	reward, err := a.opt.Loyalty.Reward(r.Context(), p.tenant.ID, id)
	if err != nil {
		a.fail(w, err)
		return
	}

	data, err := readPhoto(w, r)
	if err != nil {
		var tooLarge *tooLargeError
		var unsupported *unsupportedError
		switch {
		case errors.As(err, &tooLarge):
			writeErr(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Фото больше 3 МБ. Уменьшите размер.")
		case errors.As(err, &unsupported):
			writeErr(w, http.StatusUnsupportedMediaType, "unsupported_media", "Поддерживаются только JPG и PNG.")
		default:
			writeErr(w, http.StatusBadRequest, "validation", "Прикрепите файл «photo».")
		}
		return
	}

	name := fmt.Sprintf("%d-%d%s", reward.ID, time.Now().UnixNano(), photoExts[http.DetectContentType(data)])
	dir := filepath.Join(a.opt.DataDir, "rewards", p.tenant.WebhookPath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		a.fail(w, err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o640); err != nil {
		a.fail(w, err)
		return
	}
	path := "/media/" + p.tenant.WebhookPath + "/rewards/" + name
	updated, err := a.opt.Loyalty.SetRewardPhoto(r.Context(), p.tenant.ID, reward.ID, &path)
	if err != nil {
		a.fail(w, err)
		return
	}
	a.removePhoto(p.tenant.WebhookPath, reward.PhotoPath)
	writeJSON(w, http.StatusOK, newRewardDTO(updated))
}

// handleRewardPhotoDelete detaches the photo from a reward.
func (a *api) handleRewardPhotoDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "validation", "Некорректный идентификатор награды.")
		return
	}
	p := current(r)
	reward, err := a.opt.Loyalty.Reward(r.Context(), p.tenant.ID, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	updated, err := a.opt.Loyalty.SetRewardPhoto(r.Context(), p.tenant.ID, reward.ID, nil)
	if err != nil {
		a.fail(w, err)
		return
	}
	a.removePhoto(p.tenant.WebhookPath, reward.PhotoPath)
	writeJSON(w, http.StatusOK, newRewardDTO(updated))
}

// handlePhoto serves a stored photo. Reward photos are public: knowing the
// URL requires having seen the catalog, and nothing personal is in them.
func (a *api) handlePhoto(w http.ResponseWriter, r *http.Request) {
	slug, file := chi.URLParam(r, "slug"), chi.URLParam(r, "file")
	if !slugRx.MatchString(slug) || !photoRx.MatchString(file) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, filepath.Join(a.opt.DataDir, "rewards", slug, file))
}

// removePhoto deletes a previously stored photo, ignoring a missing file.
func (a *api) removePhoto(slug string, old *string) {
	if old == nil {
		return
	}
	_, file, _ := strings.Cut(*old, "/rewards/")
	if !photoRx.MatchString(file) {
		return
	}
	if err := os.Remove(filepath.Join(a.opt.DataDir, "rewards", slug, file)); err != nil && !errors.Is(err, os.ErrNotExist) {
		a.opt.Logger.Warn("remove old reward photo", "err", err)
	}
}

type tooLargeError struct{}
type unsupportedError struct{}

func (*tooLargeError) Error() string    { return "photo too large" }
func (*unsupportedError) Error() string { return "unsupported photo format" }

// readPhoto reads the multipart "photo" field, enforcing the size limit
// and checking that the bytes really are a JPEG or PNG image.
func readPhoto(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPhotoBytes+(1<<20))
	file, _, err := r.FormFile("photo")
	if err != nil {
		return nil, err
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxPhotoBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPhotoBytes {
		return nil, &tooLargeError{}
	}
	kind := http.DetectContentType(data)
	if _, ok := photoExts[kind]; !ok {
		return nil, &unsupportedError{}
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
		return nil, &unsupportedError{}
	}
	return data, nil
}
