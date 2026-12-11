package closegrain

import (
	"encoding/binary"
	"go/token"
	"slices"
)

type valueKind uint8

const (
	vUnknown valueKind = iota
	vNil
	vNonNil
	vFalse
	vTrue
	vHandle
)

type value struct {
	kind valueKind
	id   int // one-based capability identity
}

type resource struct {
	open     bool
	owned    bool
	origin   token.Pos
	closedAt token.Pos
}

type deferred struct {
	handle value
	pos    token.Pos
}

type point struct {
	pos    token.Pos
	detail string
}

type state struct {
	locals      []value
	params      []value
	files       []resource
	defers      []deferred
	born        []token.Pos
	lost        []token.Pos
	trace       []point
	speculative bool
}

func (s state) clone() state {
	s.locals = slices.Clone(s.locals)
	s.params = slices.Clone(s.params)
	s.files = slices.Clone(s.files)
	s.defers = slices.Clone(s.defers)
	s.born = slices.Clone(s.born)
	s.lost = slices.Clone(s.lost)
	s.trace = slices.Clone(s.trace)
	return s
}

func (s *state) note(pos token.Pos, detail string) {
	const maxEvidence = 9
	if len(s.trace) == maxEvidence {
		s.trace = append(slices.Clone(s.trace[1:]), point{pos, detail})
	} else {
		s.trace = append(slices.Clone(s.trace), point{pos, detail})
	}
}

func sortedInsert(positions []token.Pos, pos token.Pos) []token.Pos {
	i, found := slices.BinarySearch(positions, pos)
	if found {
		return positions
	}
	return slices.Insert(positions, i, pos)
}

func (s *state) hold(r resource) value {
	s.files = append(s.files, r)
	if r.owned {
		s.born = sortedInsert(s.born, r.origin)
	}
	return value{vHandle, len(s.files)}
}

// normalize gives equivalent alias partitions identical IDs even if allocations
// happened in different dynamic iterations. Only references that survive this
// program point keep a concrete abstract handle.
func (s *state) normalize() {
	files := make([]resource, 0, len(s.files))
	ids := make([]int, len(s.files)+1)
	migrate := func(v value) value {
		if v.kind != vHandle {
			return v
		}
		if ids[v.id] == 0 {
			files = append(files, s.files[v.id-1])
			ids[v.id] = len(files)
		}
		return value{vHandle, ids[v.id]}
	}
	for i, v := range s.params {
		s.params[i] = migrate(v)
	}
	for i, v := range s.locals {
		s.locals[i] = migrate(v)
	}
	for i, d := range s.defers {
		s.defers[i].handle = migrate(d.handle)
	}
	for i, r := range s.files {
		if ids[i+1] == 0 && r.open && r.owned {
			s.lost = sortedInsert(s.lost, r.origin)
		}
	}
	s.files = files
}

func appendValues(key []byte, values []value) []byte {
	key = binary.AppendUvarint(key, uint64(len(values)))
	for _, v := range values {
		key = append(key, byte(v.kind))
		if v.kind == vHandle {
			key = binary.AppendUvarint(key, uint64(v.id))
		}
	}
	return key
}

func appendResources(key []byte, files []resource) []byte {
	key = binary.AppendUvarint(key, uint64(len(files)))
	for _, f := range files {
		var flags byte
		if f.open {
			flags |= 1
		}
		if f.owned {
			flags |= 2
		}
		key = append(key, flags)
		key = binary.AppendUvarint(key, uint64(f.origin))
		key = binary.AppendUvarint(key, uint64(f.closedAt))
	}
	return key
}

func (s state) key() string {
	key := appendValues(nil, s.locals)
	key = append(key, truthBit(s.speculative))
	key = appendValues(key, s.params)
	key = appendResources(key, s.files)
	key = binary.AppendUvarint(key, uint64(len(s.defers)))
	for _, d := range s.defers {
		key = appendValues(key, []value{d.handle})
		key = binary.AppendUvarint(key, uint64(d.pos))
	}
	for _, sites := range [][]token.Pos{s.born, s.lost} {
		key = binary.AppendUvarint(key, uint64(len(sites)))
		for _, p := range sites {
			key = binary.AppendUvarint(key, uint64(p))
		}
	}
	return string(key)
}

type summaryInput struct {
	params      []value
	files       []resource
	speculative bool
}

func rootArguments(f *function) summaryInput {
	args := summaryInput{params: make([]value, len(f.params))}
	for i, p := range f.params {
		if p.file {
			args.files = append(args.files, resource{open: true})
			args.params[i] = value{vHandle, len(args.files)}
		}
	}
	return args
}

// Inputs describe the caller's alias classes in argument order, independent of
// its variable names and local allocation positions. IDs are mapped back when
// a summary is applied.
func arguments(s state, values []value) (summaryInput, []int) {
	ids := make(map[int]int)
	arg := summaryInput{params: make([]value, len(values)), speculative: s.speculative}
	var callerIDs []int
	for i, v := range values {
		if v.kind == vHandle {
			if ids[v.id] == 0 {
				callerIDs = append(callerIDs, v.id)
				arg.files = append(arg.files, resource{open: s.files[v.id-1].open})
				ids[v.id] = len(arg.files)
			}
			v.id = ids[v.id]
		}
		arg.params[i] = v
	}
	return arg, callerIDs
}

type outcome struct {
	values      []value
	files       []resource
	speculative bool
}

func (s state) outcome(values []value) outcome {
	o := outcome{values: slices.Clone(values), speculative: s.speculative}
	ids := make(map[int]int)
	retain := func(v value) value {
		if v.kind != vHandle {
			return v
		}
		if ids[v.id] == 0 {
			o.files = append(o.files, s.files[v.id-1])
			ids[v.id] = len(o.files)
		}
		return value{vHandle, ids[v.id]}
	}
	for _, p := range s.params {
		retain(p)
	}
	for i, v := range o.values {
		o.values[i] = retain(v)
	}
	return o
}

func truthBit(boolean bool) byte {
	if boolean {
		return 1
	}
	return 0
}
