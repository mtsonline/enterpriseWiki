package importfile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// blobPart is the size of the parts a file is sent in.
const blobPart = 1 << 20

// Sender sends one part of a delivery: the stream of Importer.Import.
type Sender interface {
	Send(*pluginv1.ImportItem) error
}

// StreamWriter delivers an import file from the Importer service of an SDK
// plugin: lines, files and the manifest, which the wiki builds into the
// file and checks like an uploaded one. The rules are those of Writer:
// lines in the order of Kinds, a file named by the SHA-256 AddFile
// returns, Close last.
type StreamWriter struct {
	send    Sender
	lastIdx int
	closed  bool
}

// NewStreamWriter returns a writer that sends to s.
func NewStreamWriter(s Sender) *StreamWriter { return &StreamWriter{send: s} }

// errClosed is returned after Close.
var errClosed = errors.New("the delivery is closed")

// Add sends a line. Lines must come in the order of Kinds.
func (w *StreamWriter) Add(l *Line) error {
	if w.closed {
		return errClosed
	}
	idx := KindIndex(l.Kind)
	if idx < 0 {
		return fmt.Errorf("unknown kind %q", l.Kind)
	}
	if idx < w.lastIdx {
		return fmt.Errorf("line of kind %q after a line of kind %q", l.Kind, Kinds[w.lastIdx])
	}
	w.lastIdx = idx
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return w.send.Send(&pluginv1.ImportItem{Item: &pluginv1.ImportItem_Line{Line: &pluginv1.ImportLine{Json: string(data)}}})
}

// AddFile sends the content of r in parts and returns its SHA-256 sum
// (hex), by which lines name it, and its size.
func (w *StreamWriter) AddFile(r io.Reader) (sum string, size int64, err error) {
	if w.closed {
		return "", 0, errClosed
	}
	h := sha256.New()
	buf := make([]byte, blobPart)
	next := make([]byte, blobPart)
	n, rerr := io.ReadFull(r, buf)
	for {
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			return "", 0, rerr
		}
		last := rerr != nil
		var m int
		var nerr error
		if !last {
			// read ahead: a part is the last when nothing follows it
			m, nerr = io.ReadFull(r, next)
			if m == 0 && (errors.Is(nerr, io.EOF) || errors.Is(nerr, io.ErrUnexpectedEOF)) {
				last = true
			}
		}
		h.Write(buf[:n])
		size += int64(n)
		part := &pluginv1.ImportBlob{Data: buf[:n], Last: last}
		if last {
			sum = hex.EncodeToString(h.Sum(nil))
			part.Sha256 = sum
		}
		if err := w.send.Send(&pluginv1.ImportItem{Item: &pluginv1.ImportItem_Blob{Blob: part}}); err != nil {
			return "", 0, err
		}
		if last {
			return sum, size, nil
		}
		buf, next = next, buf
		n, rerr = m, nerr
	}
}

// Progress tells the wiki how far the delivery is and where to go on
// after an interruption (resume comes back in ImportRequest.resume).
func (w *StreamWriter) Progress(done, total int64, resume string) error {
	return w.send.Send(&pluginv1.ImportItem{Item: &pluginv1.ImportItem_Progress{Progress: &pluginv1.ImportProgress{Done: done, Total: total, Resume: resume}}})
}

// Warn names something of the source the plugin could not deliver.
func (w *StreamWriter) Warn(sourceID, message string) error {
	return w.send.Send(&pluginv1.ImportItem{Item: &pluginv1.ImportItem_Warning{Warning: &pluginv1.ImportWarning{SourceId: sourceID, Message: message}}})
}

// Close sends the manifest and the report (nil: none) and ends the
// delivery. The wiki fills in counts, entries and files of the manifest.
func (w *StreamWriter) Close(m *Manifest, report []byte) error {
	if w.closed {
		return errClosed
	}
	w.closed = true
	m.Format, m.Version = Format, Version
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return w.send.Send(&pluginv1.ImportItem{Item: &pluginv1.ImportItem_Manifest{Manifest: &pluginv1.ImportManifest{ManifestJson: string(data), ReportJson: string(report)}}})
}
