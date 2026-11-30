package turns

import "io"

// Stat is what one class took.
type Stat struct {
	Turns      int
	CacheWrite int64 // estimated cache-creation tokens caused by the class
}

// Report is the classification of one Run.
type Report struct {
	Turns int
	// Stats holds one entry per class.
	Stats map[Class]Stat
	// Base is the cache write of the first turn: the context the Run was
	// started with, which no tool call caused.
	Base int64
	// CacheWrite is the total cache-creation tokens of the stream.
	CacheWrite int64
	CostUSD    float64
}

// Analyze classifies the turns of a stream-json session stream (D-166).
//
// A turn is one model response. Its class is the class of its first call that
// is not work; a response without calls (the closing message) is work. The
// cache write of a response is the new content put into the context since the
// one before it, which is the result of that one's tool calls: it is
// attributed to those calls, split by the size of their results. The first
// response's write is Base.
func Analyze(r io.Reader, opt Options) (*Report, error) {
	p, err := parse(r)
	if err != nil {
		return nil, err
	}
	newClassifier(opt).classify(p)
	rep := &Report{Turns: len(p.turns), Stats: map[Class]Stat{}, CostUSD: p.cost}
	for i, t := range p.turns {
		rep.CacheWrite += t.cacheWrite
		cls := Work
		for _, cl := range t.calls {
			if cl.class != Work {
				cls = cl.class
				break
			}
		}
		s := rep.Stats[cls]
		s.Turns++
		rep.Stats[cls] = s
		if i == 0 || len(p.turns[i-1].calls) == 0 {
			rep.Base += t.cacheWrite
			continue
		}
		attribute(rep, p.turns[i-1].calls, t.cacheWrite)
	}
	return rep, nil
}

// attribute splits tokens over calls by result size; the remainder goes to
// the first call.
func attribute(rep *Report, calls []*call, tokens int64) {
	var total int64
	for _, c := range calls {
		total += int64(len(c.result)) + 1
	}
	var given int64
	shares := make([]int64, len(calls))
	for i, c := range calls {
		shares[i] = tokens * (int64(len(c.result)) + 1) / total
		given += shares[i]
	}
	shares[0] += tokens - given
	for i, c := range calls {
		s := rep.Stats[c.class]
		s.CacheWrite += shares[i]
		rep.Stats[c.class] = s
	}
}
