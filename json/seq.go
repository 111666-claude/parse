package json

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/tdewolff/parse/v2"
)

// RS is the record separator (U+001E) that starts each record of a JSON text sequence, LF terminates it. See RFC 7464.
const (
	rs = 0x1E
	lf = 0x0A
)

// ErrTruncatedRecord is returned for records whose top-level value is a number or literal (true, false, null) that is not terminated by LF. Such values are not self-delimiting, so the record may have been truncated (RFC 7464 section 2.4).
var ErrTruncatedRecord = errors.New("json: record may be truncated: top-level number or literal not followed by LF")

// ErrIncompleteRecord is returned for records that do not hold a complete JSON document, e.g. when the sequence was truncated.
var ErrIncompleteRecord = errors.New("json: incomplete JSON document")

// ErrInvalidUTF8 is returned for records that are not valid UTF-8.
var ErrInvalidUTF8 = errors.New("json: record is not valid UTF-8")

// RecordError describes an invalid record in a JSON text sequence. The record is skipped and reading continues at the next RS.
type RecordError struct {
	Seq  int    // index of the record in the sequence
	Data []byte // raw record bytes (without RS and trailing LF)
	Err  error  // why the record is invalid, often a *parse.Error with line and column
}

// Error returns the string representation of the record error.
func (e *RecordError) Error() string {
	return fmt.Sprintf("json: invalid record %d: %v", e.Seq, e.Err)
}

// Unwrap returns the underlying error.
func (e *RecordError) Unwrap() error {
	return e.Err
}

// SeqReader reads a JSON text sequence (RFC 7464) from an io.Reader and delivers one record at a time as it completes, without buffering the whole sequence. Records are framed by RS and validated as JSON; invalid records are reported through RecordErr and reading resumes at the next RS. Consecutive RS (or RS followed only by LF) do not produce empty records. Bytes before the first RS are ignored.
type SeqReader struct {
	r   io.Reader
	buf []byte
	tmp []byte

	record  []byte
	recErr  *RecordError
	seq     int
	err     error
	eof     bool
	started bool
}

// NewSeqReader returns a new SeqReader reading a JSON text sequence from r.
func NewSeqReader(r io.Reader) *SeqReader {
	return &SeqReader{
		r:   r,
		tmp: make([]byte, 4096),
		seq: -1,
	}
}

// Next advances to the next record and reports whether one is available. After Next returns false, Err returns io.EOF or the read error that stopped the sequence.
func (s *SeqReader) Next() bool {
	if s.err != nil {
		return false
	}
	for {
		if !s.started {
			if i := bytes.IndexByte(s.buf, rs); i != -1 {
				s.buf = s.buf[i+1:]
				s.started = true
				continue
			}
			s.buf = s.buf[:0]
			if s.err != nil {
				return false
			} else if s.eof {
				s.err = io.EOF
				return false
			}
			s.fill()
			continue
		}
		if i := bytes.IndexByte(s.buf, rs); i != -1 {
			rec := s.buf[:i]
			s.buf = s.buf[i+1:]
			if s.deliver(rec) {
				return true
			}
			continue
		}
		if s.err != nil {
			return false
		}
		if s.eof {
			// final record terminated by EOF instead of RS
			rec := s.buf
			s.buf = nil
			s.err = io.EOF
			return s.deliver(rec)
		}
		s.fill()
	}
}

// Record returns the raw JSON of the current record, or nil when the record is invalid (see RecordErr). The slice is owned by the caller.
func (s *SeqReader) Record() []byte {
	return s.record
}

// RecordErr returns the *RecordError of the current record, or nil when the record is valid.
func (s *SeqReader) RecordErr() *RecordError {
	return s.recErr
}

// Seq returns the index of the current record in the sequence, counting valid and invalid records.
func (s *SeqReader) Seq() int {
	return s.seq
}

// Err returns io.EOF when the sequence has been fully consumed, or the read error that stopped it.
func (s *SeqReader) Err() error {
	return s.err
}

// fill reads one more chunk into the buffer.
func (s *SeqReader) fill() {
	for !s.eof && s.err == nil {
		n, err := s.r.Read(s.tmp)
		if 0 < n {
			s.buf = append(s.buf, s.tmp[:n]...)
		}
		if err == io.EOF {
			s.eof = true
		} else if err != nil {
			s.err = err
		}
		if 0 < n || err != nil {
			return
		}
	}
}

// deliver validates one record and sets it as the current one. It reports false for empty records, which are skipped.
func (s *SeqReader) deliver(rec []byte) bool {
	terminated := 0 < len(rec) && rec[len(rec)-1] == lf
	if terminated {
		rec = rec[:len(rec)-1]
	}
	if len(rec) == 0 {
		return false
	}
	s.seq++
	data := make([]byte, len(rec))
	copy(data, rec)
	s.record = nil
	s.recErr = nil
	if err := validateRecord(data, terminated); err != nil {
		s.recErr = &RecordError{Seq: s.seq, Data: data, Err: err}
	} else {
		s.record = data
	}
	return true
}

// validateRecord checks that b is valid UTF-8 holding exactly one complete JSON document. terminated reports whether the record was followed by LF, required for top-level numbers and literals.
func validateRecord(b []byte, terminated bool) error {
	if !utf8.Valid(b) {
		return ErrInvalidUTF8
	}
	p := NewParser(parse.NewInputBytes(b))
	top := ErrorGrammar
	for {
		gt, _ := p.Next()
		if gt == ErrorGrammar {
			if p.Err() != io.EOF {
				return p.Err()
			} else if top == ErrorGrammar || p.State() != ValueState {
				return ErrIncompleteRecord
			}
			break
		} else if top == ErrorGrammar {
			top = gt
		}
	}
	if !terminated && (top == NumberGrammar || top == LiteralGrammar) {
		return ErrTruncatedRecord
	}
	return nil
}

////////////////////////////////////////////////////////////////

// SeqWriter writes a JSON text sequence (RFC 7464) to an io.Writer. Each record is written as RS, the JSON document, and LF.
type SeqWriter struct {
	w   io.Writer
	err error
}

// NewSeqWriter returns a new SeqWriter writing a JSON text sequence to w.
func NewSeqWriter(w io.Writer) *SeqWriter {
	return &SeqWriter{w: w}
}

// Write validates doc as a single JSON document and writes it as one record. Invalid documents are rejected before anything is written, so no partial record is ever emitted.
func (w *SeqWriter) Write(doc []byte) error {
	if w.err != nil {
		return w.err
	}
	if bytes.IndexByte(doc, rs) != -1 {
		return errors.New("json: document contains a record separator")
	}
	if err := validateRecord(doc, true); err != nil {
		return err
	}
	rec := make([]byte, 0, len(doc)+2)
	rec = append(rec, rs)
	rec = append(rec, doc...)
	rec = append(rec, lf)
	if _, err := w.w.Write(rec); err != nil {
		w.err = err
		return err
	}
	return nil
}

// Err returns the first write error encountered, if any.
func (w *SeqWriter) Err() error {
	return w.err
}
