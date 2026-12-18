package reviewgroups

import (
	"context"
	"database/sql"
	"errors"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/store"
)

// A group's version keeps the images its review was given, the members'
// description and session images, as a pull request's version does
// (store.Version.Attachments), so its page shows the screenshots and clips
// its overview and sections place. Rows are only added, with their version.
func createAttachmentTable(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS version_attachments(group_id TEXT NOT NULL, version INTEGER NOT NULL, id TEXT NOT NULL, content_type TEXT NOT NULL, bytes BLOB NOT NULL, PRIMARY KEY(group_id, version, id)) WITHOUT ROWID`)
	return err
}

// validAttachments checks a version's images as the pull request store
// does: at most store.MaxAttachments, each ID once, each within its size
// and of the content type its bytes are.
func validAttachments(attachments []store.Attachment) error {
	if len(attachments) > store.MaxAttachments {
		return errors.New("too many stored attachments")
	}
	seen := map[string]bool{}
	for _, a := range attachments {
		mime, _, _, ok := bundle.SniffMedia(a.Bytes, bundle.IsVideo(a.ContentType))
		if !bundle.ValidAttachmentID(a.ID) || seen[a.ID] || int64(len(a.Bytes)) > store.MaxAttachmentSize(a.ContentType) || !ok || mime != a.ContentType {
			return errors.New("invalid stored attachment")
		}
		seen[a.ID] = true
	}
	return nil
}

// Attachment returns an image of the group's version, store.ErrNotFound
// when the version has none of that ID.
func (s *Store) Attachment(ctx context.Context, id string, version int, attachment string) (store.Attachment, error) {
	out := store.Attachment{ID: attachment}
	err := s.db.QueryRowContext(ctx, `SELECT content_type,bytes FROM version_attachments WHERE group_id=? AND version=? AND id=?`, id, version, attachment).Scan(&out.ContentType, &out.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Attachment{}, store.ErrNotFound
	}
	return out, err
}
