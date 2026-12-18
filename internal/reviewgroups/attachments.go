package reviewgroups

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/reviewv2"
)

// A group's version keeps the images its review was given, the members'
// description and session images, as a pull request's version does
// (store.Version.Attachments), so its page shows the screenshots and clips
// its overview and sections place. As in the pull request store they are
// content-addressed: group_attachment_blobs holds one copy of each distinct
// image, by the SHA-256 of its bytes, so regenerating a group with the same
// images stores no new bytes, and a clip's bytes are a file
// (store.WriteClip) under the store's directory, its blob row holding none;
// group_version_attachments maps a version's IDs to them. Rows and files are
// only added.
func createAttachmentTable(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS group_attachment_blobs(sha256 TEXT PRIMARY KEY, content_type TEXT NOT NULL, bytes BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS group_version_attachments(group_id TEXT NOT NULL, version INTEGER NOT NULL, id TEXT NOT NULL, sha256 TEXT NOT NULL, PRIMARY KEY(group_id, version, id)) WITHOUT ROWID;`)
	return err
}

// putAttachments stores a version's images in tx, a clip's file first.
func (s *Store) putAttachments(ctx context.Context, tx *sql.Tx, id string, version int, attachments []store.Attachment) error {
	for _, a := range attachments {
		sum := sha256.Sum256(a.Bytes)
		key, content := hex.EncodeToString(sum[:]), a.Bytes
		if bundle.IsVideo(a.ContentType) {
			if err := store.WriteClip(s.root, a); err != nil {
				return err
			}
			content = []byte{}
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO group_attachment_blobs(sha256,content_type,bytes) VALUES(?,?,?)`, key, a.ContentType, content); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO group_version_attachments(group_id,version,id,sha256) VALUES(?,?,?,?)`, id, version, a.ID, key); err != nil {
			return err
		}
	}
	return nil
}

// validAttachments checks a version's images as the pull request store
// does: at most store.MaxAttachments, each ID once and listed in the
// document's index.attachments, each within its size and of the content
// type its bytes are.
func validAttachments(document []byte, attachments []store.Attachment) error {
	if len(attachments) > store.MaxAttachments {
		return errors.New("too many stored attachments")
	}
	listed := reviewv2.RefsOfIndex(indexOf(document)).Attachments
	seen := map[string]bool{}
	for _, a := range attachments {
		mime, _, _, ok := bundle.SniffMedia(a.Bytes, bundle.IsVideo(a.ContentType))
		if !bundle.ValidAttachmentID(a.ID) || !listed[a.ID] || seen[a.ID] || int64(len(a.Bytes)) > store.MaxAttachmentSize(a.ContentType) || !ok || mime != a.ContentType {
			return errors.New("invalid stored attachment")
		}
		seen[a.ID] = true
	}
	return nil
}

// indexOf is a document's index, nil when it has none.
func indexOf(document []byte) json.RawMessage {
	var doc struct {
		Index json.RawMessage `json:"index"`
	}
	_ = json.Unmarshal(document, &doc)
	return doc.Index
}

// Attachment returns an image of the group's version, store.ErrNotFound
// when the version has none of that ID. A clip has its file's Path in place
// of Bytes.
func (s *Store) Attachment(ctx context.Context, id string, version int, attachment string) (store.Attachment, error) {
	out := store.Attachment{ID: attachment}
	var key string
	err := s.db.QueryRowContext(ctx, `SELECT b.sha256,b.content_type,b.bytes FROM group_version_attachments v JOIN group_attachment_blobs b ON b.sha256=v.sha256 WHERE v.group_id=? AND v.version=? AND v.id=?`, id, version, attachment).Scan(&key, &out.ContentType, &out.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Attachment{}, store.ErrNotFound
	}
	if err == nil && bundle.IsVideo(out.ContentType) {
		out.Bytes, out.Path = nil, store.ClipPath(s.root, key)
		if _, statErr := os.Stat(out.Path); statErr != nil {
			return store.Attachment{}, store.ErrNotFound
		}
	}
	return out, err
}
