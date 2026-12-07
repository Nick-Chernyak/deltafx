package engine

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"deltafx/internal/conversation"
	"deltafx/internal/images"
)

type blobRef struct {
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

// Image MIME and order belong to the message. Identical bytes, including
// an image returned by a tool and later pasted by the user, share one file.
type imageBlob struct {
	blobRef
	MIME   string `json:"mime"`
	Name   string `json:"name,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

type storedMessage struct {
	conversation.Message
	ImageBlobs []imageBlob `json:"imageBlobs,omitempty"`
	OutputBlob *blobRef    `json:"savedOutputBlob,omitempty"`
}

func storeMessage(dir string, m conversation.Message) (storedMessage, error) {
	record := storedMessage{Message: m}
	record.Images = nil
	for _, img := range m.Images {
		data, err := base64.StdEncoding.DecodeString(img.Data)
		if err != nil {
			return storedMessage{}, fmt.Errorf("decode chat image: %w", err)
		}
		hash, err := writeBlob(dir, data)
		if err != nil {
			return storedMessage{}, err
		}
		w, h, _ := images.Dimensions(data)
		record.ImageBlobs = append(record.ImageBlobs, imageBlob{MIME: img.MIME, Name: img.Name, Width: w, Height: h, blobRef: blobRef{SHA256: hash, Bytes: len(data)}})
	}
	if m.SavedOutput != "" {
		hash, err := writeBlob(dir, []byte(m.SavedOutput))
		if err != nil {
			return storedMessage{}, err
		}
		record.OutputBlob = &blobRef{SHA256: hash, Bytes: len(m.SavedOutput)}
		record.SavedOutput = ""
	}
	return record, nil
}

func loadMessage(dir string, record storedMessage) (conversation.Message, error) {
	m := record.Message
	if len(m.Images) != 0 {
		return m, errors.New("inline image in a blob-backed message")
	}
	for _, ref := range record.ImageBlobs {
		data, err := readBlob(dir, ref.SHA256, ref.Bytes)
		if err != nil {
			return m, err
		}
		m.Images = append(m.Images, conversation.Image{MIME: ref.MIME, Name: ref.Name, Data: base64.StdEncoding.EncodeToString(data)})
	}
	if ref := record.OutputBlob; ref != nil {
		data, err := readBlob(dir, ref.SHA256, ref.Bytes)
		if err != nil {
			return m, err
		}
		m.SavedOutput = string(data)
	}
	return m, nil
}

func validBlobHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for _, ch := range hash {
		if !strings.ContainsRune("0123456789abcdef", ch) {
			return false
		}
	}
	return true
}

// Open relative to the session. A link escaping its directory cannot cause
// another chat's or workspace's files to be used as undo data.
func blobDirectory(dir string, create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	session, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	if create {
		if err := session.Mkdir("blobs", 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	return session.OpenRoot("blobs")
}

func readBlob(dir, hash string, size int) ([]byte, error) {
	if !validBlobHash(hash) || size < 0 || size > images.MaxSourceBytes {
		return nil, errors.New("invalid session blob reference")
	}
	root, err := blobDirectory(dir, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return verifiedBlob(root, hash, size)
}

func verifiedBlob(root *os.Root, hash string, size int) ([]byte, error) {
	f, err := root.Open(hash)
	if err != nil {
		return nil, fmt.Errorf("open session blob %s: %w", hash, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(size) {
		return nil, fmt.Errorf("wrong size or file type for session blob %s", hash)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(size)+1))
	if err != nil {
		return nil, err
	}
	if len(data) != size || contentDigest(data) != hash {
		return nil, fmt.Errorf("damaged session blob %s", hash)
	}
	return data, nil
}

func writeBlob(dir string, data []byte) (string, error) {
	if len(data) > images.MaxSourceBytes {
		return "", errors.New("session blob exceeds 20 MiB")
	}
	hash := contentDigest(data)
	root, err := blobDirectory(dir, true)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if _, err := verifiedBlob(root, hash, len(data)); err == nil {
		return hash, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	folder, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer folder.Close()
	stage, err := openUndoFile(folder, ".blob-"+makeID(), true)
	if err != nil {
		return "", err
	}
	published := false
	defer func() {
		if !published {
			_ = deleteUndoFile(stage)
		}
		stage.Close()
	}()
	if err := setUndoDisposition(stage, true); err != nil {
		return "", err
	}
	if _, err := stage.Write(data); err != nil {
		return "", err
	}
	if err := stage.Sync(); err != nil {
		return "", err
	}
	if err := setUndoDisposition(stage, false); err != nil {
		return "", err
	}
	// Publish by handle without replacing a concurrently published blob.
	// A referenced filename always denotes a fully written object.
	if err := renameUndoFile(stage, folder, hash); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		_, err = verifiedBlob(root, hash, len(data))
		return hash, err
	}
	published = true
	return hash, nil
}

func storeChange(dir string, r fileChange) (fileChange, error) {
	if !r.Existed || r.BeforeBlob != "" {
		return r, validateStoredChange(r)
	}
	var err error
	if len(r.Before) > maxUndoFile {
		return r, errors.New("oversize undo before-image")
	}
	r.BeforeBlob, err = writeBlob(dir, r.Before)
	if err != nil {
		return r, err
	}
	r.BeforeSize = len(r.Before)
	r.Before = nil
	return r, validateStoredChange(r)
}

func validateStoredChange(r fileChange) error {
	if err := validateChange(r); err != nil {
		return err
	}
	if len(r.Before) > 0 || r.Existed != (r.BeforeBlob != "") || r.BeforeSize < 0 || r.BeforeSize > maxUndoFile ||
		(r.Existed && !validBlobHash(r.BeforeBlob)) || (!r.Existed && r.BeforeSize != 0) {
		return errors.New("invalid undo before-image reference")
	}
	return nil
}

// Before-images expire with the bounded undo stack. Replay folds the whole
// tail before opening objects, so historical undo events can still refer to
// expired hashes. Images and archived tool results remain live in history.
func reclaimUndoBlobs(j *journal, previous []fileChange) error {
	if len(previous) == 0 || j.cursor == nil {
		return nil
	}
	if len(j.Changes) >= len(previous) && j.Changes[0].ID == previous[0].ID {
		return nil // append or phase transition, no evictions
	}
	candidates := make(map[string]bool)
	for _, change := range previous {
		if validBlobHash(change.BeforeBlob) {
			candidates[change.BeforeBlob] = true
		}
	}
	for _, change := range j.Changes {
		delete(candidates, change.BeforeBlob)
	}
	if len(candidates) == 0 {
		return nil
	}
	for _, m := range j.cursor.State.Messages {
		for _, pic := range m.ImageBlobs {
			delete(candidates, pic.SHA256)
		}
		if m.OutputBlob != nil {
			delete(candidates, m.OutputBlob.SHA256)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	dir, err := sessionDir(j.ID)
	if err != nil {
		return err
	}
	blobs, err := blobDirectory(dir, false)
	if err != nil {
		return err
	}
	defer blobs.Close()
	for hash := range candidates {
		if err := blobs.Remove(hash); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
