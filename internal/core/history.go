package core

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
)

// Record is one entry in the append-only ground-truth history. Everything that
// happens in a run — every dispatched event and every fact a handler chooses to
// note — becomes a Record, in order. The history is the canonical account of a
// run; later milestones (checker, shrinker) consume it.
type Record struct {
	At     Time   // virtual instant the record was written
	Seq    uint64 // global monotonic order across all records in the run
	Kind   string // short tag, e.g. "event:tap" or "payment.captured"
	Detail string // optional deterministic payload (no pointers, maps or times)
}

// String renders a record as a single timeline line.
func (r Record) String() string {
	if r.Detail == "" {
		return fmt.Sprintf("%12s  %s", r.At, r.Kind)
	}
	return fmt.Sprintf("%12s  %-24s %s", r.At, r.Kind, r.Detail)
}

// History is the append-only log for one run.
type History struct {
	records []Record
}

// Append adds r to the log. Callers go through Engine.Record / Engine.Run, which
// fill in At and Seq; this is exported mainly for tests and replay.
func (h *History) Append(r Record) { h.records = append(h.records, r) }

// Records returns the entries in order. The slice is the live backing store —
// treat it as read-only.
func (h *History) Records() []Record { return h.records }

// Len is the number of records.
func (h *History) Len() int { return len(h.records) }

// Hash returns the SHA-256 of a canonical, length-prefixed encoding of the
// history, hex-encoded. Determinism rests on this being a pure function of the
// record sequence: fields are written in fixed order, every variable-length
// field is length-prefixed (so no two distinct histories collide by field-
// boundary ambiguity), and no field may carry a pointer, map or wall-clock
// value. Equal hash <=> byte-identical history. See DECISIONS.md D-004.
func (h *History) Hash() string {
	s := sha256.New()
	var num [8]byte
	writeNum := func(v uint64) {
		binary.BigEndian.PutUint64(num[:], v)
		s.Write(num[:])
	}
	writeStr := func(str string) {
		writeNum(uint64(len(str)))
		io.WriteString(s, str)
	}
	writeNum(uint64(len(h.records)))
	for _, r := range h.records {
		writeNum(uint64(r.At))
		writeNum(r.Seq)
		writeStr(r.Kind)
		writeStr(r.Detail)
	}
	return hex.EncodeToString(s.Sum(nil))
}

// Dump renders the whole history as a human-readable timeline.
func (h *History) Dump() string {
	var b strings.Builder
	for _, r := range h.records {
		b.WriteString(r.String())
		b.WriteByte('\n')
	}
	return b.String()
}
