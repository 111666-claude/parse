package json

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/test"
)

// anyParseError marks records expected to fail with a *parse.Error.
var anyParseError = &parse.Error{}

// shortReader returns at most n bytes per Read to exercise short reads.
type shortReader struct {
	r io.Reader
	n int
}

func (r *shortReader) Read(b []byte) (int, error) {
	if r.n < len(b) {
		b = b[:r.n]
	}
	return r.r.Read(b)
}

type seqRecord struct {
	seq    int
	record string
	err    error // expected RecordError.Err, nil for valid records
}

func testSeqReader(t *testing.T, r io.Reader, expected []seqRecord) {
	s := NewSeqReader(r)
	i := 0
	for s.Next() {
		test.That(t, i < len(expected), "record", i, "must not exceed expected records size", len(expected))
		if len(expected) <= i {
			break
		}
		tt := expected[i]
		test.T(t, s.Seq(), tt.seq, "record indices must match")
		if tt.err == nil {
			test.T(t, s.RecordErr(), (*RecordError)(nil), "record must be valid")
			test.T(t, string(s.Record()), tt.record, "records must match")
		} else {
			recErr := s.RecordErr()
			test.That(t, recErr != nil, "record must be invalid")
			if recErr != nil {
				test.T(t, recErr.Seq, tt.seq, "record error indices must match")
				test.T(t, string(recErr.Data), tt.record, "record error data must match")
				if tt.err == anyParseError {
					var perr *parse.Error
					test.That(t, errors.As(recErr.Err, &perr), "record error must be a parse error")
				} else {
					test.That(t, errors.Is(recErr.Err, tt.err), "record error must be", tt.err, "got", recErr.Err)
				}
			}
			test.T(t, s.Record(), []byte(nil), "invalid records must have no record")
		}
		i++
	}
	test.T(t, i, len(expected), "record count must match")
	test.T(t, s.Err(), io.EOF)
}

func TestSeqReader(t *testing.T) {
	var seqTests = []struct {
		seq      string
		expected []seqRecord
	}{
		{"\x1e{\"a\":1}\n\x1e[true]\n", []seqRecord{
			{0, `{"a":1}`, nil},
			{1, `[true]`, nil},
		}},
		{"\x1e{\"a\":1}\n\x1e{bad}\n\x1e[true]\n", []seqRecord{
			{0, `{"a":1}`, nil},
			{1, `{bad}`, anyParseError},
			{2, `[true]`, nil},
		}},
		{"\x1e\x1e\n\x1e{\"a\":1}\n", []seqRecord{ // consecutive RS and RS LF produce no empty records
			{0, `{"a":1}`, nil},
		}},
		{"\x1e{\"a\":1}\n\x1e[true]", []seqRecord{ // last record terminated by EOF
			{0, `{"a":1}`, nil},
			{1, `[true]`, nil},
		}},
		{"\x1e{\"a\":1}\n\x1e{\"b\":", []seqRecord{ // truncated last record
			{0, `{"a":1}`, nil},
			{1, `{"b":`, ErrIncompleteRecord},
		}},
		{"\x1e5\n\x1e42", []seqRecord{ // top-level number without LF may be truncated
			{0, `5`, nil},
			{1, `42`, ErrTruncatedRecord},
		}},
		{"\x1etrue", []seqRecord{ // top-level literal without LF may be truncated
			{0, `true`, ErrTruncatedRecord},
		}},
		{"\x1e\"abc\"", []seqRecord{ // strings are self-delimiting
			{0, `"abc"`, nil},
		}},
		{"\x1e{\"a\":1}\n\x1e\xff\n\x1e[true]\n", []seqRecord{ // invalid UTF-8 record is skipped
			{0, `{"a":1}`, nil},
			{1, "\xff", ErrInvalidUTF8},
			{2, `[true]`, nil},
		}},
		{"garbage\x1e{\"a\":1}\n", []seqRecord{ // bytes before the first RS are ignored
			{0, `{"a":1}`, nil},
		}},
		{"\x1e{\"a\":\"é\"}\n", []seqRecord{ // multi-byte UTF-8 in a record
			{0, `{"a":"é"}`, nil},
		}},
		{"", []seqRecord{}},
		{"\x1e", []seqRecord{}},
	}
	for _, tt := range seqTests {
		t.Run(tt.seq, func(t *testing.T) {
			testSeqReader(t, strings.NewReader(tt.seq), tt.expected)
		})
		t.Run("short/"+tt.seq, func(t *testing.T) {
			testSeqReader(t, &shortReader{r: strings.NewReader(tt.seq), n: 1}, tt.expected)
		})
		t.Run("short3/"+tt.seq, func(t *testing.T) {
			testSeqReader(t, &shortReader{r: strings.NewReader(tt.seq), n: 3}, tt.expected)
		})
	}
}

func TestSeqReaderError(t *testing.T) {
	s := NewSeqReader(&shortReader{r: strings.NewReader("\x1e{\"a\":1}\n\x1e{bad}\n\x1e[true]\n"), n: 1})
	test.That(t, s.Next(), "first record")
	test.T(t, string(s.Record()), `{"a":1}`)
	test.That(t, s.Next(), "second record")
	recErr := s.RecordErr()
	test.That(t, recErr != nil, "second record must be invalid")
	if perr, ok := recErr.Err.(*parse.Error); ok {
		line, col, _ := perr.Position()
		test.T(t, line, 1)
		test.T(t, col, 2)
	} else {
		test.Fail(t, "not a parse error:", recErr.Err)
	}
	test.That(t, errors.Is(recErr, recErr.Err), "RecordError must unwrap")
	test.That(t, s.Next(), "third record")
	test.T(t, string(s.Record()), `[true]`)
	test.That(t, !s.Next(), "no more records")
	test.T(t, s.Err(), io.EOF)
}

func TestSeqWriter(t *testing.T) {
	var buf bytes.Buffer
	w := NewSeqWriter(&buf)
	test.T(t, w.Write([]byte(`{"a":1}`)), nil)
	test.T(t, w.Write([]byte(`[true]`)), nil)
	test.T(t, buf.String(), "\x1e{\"a\":1}\n\x1e[true]\n")

	// invalid documents are rejected and nothing is written
	n := buf.Len()
	test.That(t, w.Write([]byte(`{bad}`)) != nil, "invalid document must fail")
	test.That(t, w.Write([]byte(``)) != nil, "empty document must fail")
	test.That(t, w.Write([]byte("{\"a\":\"\x1e\"}")) != nil, "document with RS must fail")
	test.That(t, w.Write([]byte(`{"a":`)) != nil, "incomplete document must fail")
	test.T(t, buf.Len(), n, "invalid documents must not write anything")
	test.T(t, w.Err(), nil)

	// written sequence reads back
	s := NewSeqReader(&buf)
	test.That(t, s.Next(), "first record")
	test.T(t, string(s.Record()), `{"a":1}`)
	test.That(t, s.Next(), "second record")
	test.T(t, string(s.Record()), `[true]`)
	test.That(t, !s.Next(), "no more records")
	test.T(t, s.Err(), io.EOF)
}
