package entirecheckpoint

import (
	"io/fs"

	"github.com/baum-ai/agentsessions/traceprocessing"
)

func ParseHostedCheckpoint(fsys fs.FS) (*Checkpoint, error) {
	return ParseCheckpointWith(fsys, traceprocessing.Hosted)
}
