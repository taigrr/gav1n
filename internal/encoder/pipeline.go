package encoder

// jobPipe keeps frame jobs running across mini-GOP boundaries: flushQueue
// dispatches a GOP's jobs and returns, so the caller can deliver the next
// GOP's pictures and its TPL / temporal filtering overlaps the coding of
// the previous GOP. Jobs are dispatched in coding order on a fixed pool of
// cores and wait on their references, and packets are assembled in coding
// order, so the output does not depend on timing.
type jobPipe struct {
	free     chan frameCore
	tokens   chan struct{}
	inflight []*frameJob
}

// pipelineOff disables the pipeline (tests compare both paths).
var pipelineOff bool

// pipelineOn reports whether flushQueue may leave jobs running: constant
// quality hierarchical coding with frame threading.
func (e *Encoder) pipelineOn() bool {
	return !pipelineOff && e.rc == nil && e.frameThreads() > 1 && e.gopSize() > 1
}

func (e *Encoder) dispatch(j *frameJob) {
	if e.pipe == nil {
		nf := e.frameThreads()
		for len(e.cores) < nf {
			if len(e.cores) == 0 {
				e.cores = append(e.cores, e.core)
				continue
			}
			e.cores = append(e.cores, e.newCoreSameType())
		}
		th := e.workerThreads()
		p := &jobPipe{free: make(chan frameCore, nf), tokens: make(chan struct{}, th)}
		for range th {
			p.tokens <- struct{}{}
		}
		for _, c := range e.cores[:nf] {
			c.setThreads(th)
			c.setTokens(p.tokens)
			p.free <- c
		}
		e.pipe = p
	}
	p := e.pipe
	p.inflight = append(p.inflight, j)
	c := <-p.free
	go func() {
		e.runJob(c, j)
		p.free <- c
	}()
}

// drainPipe assembles finished jobs in coding order (all of them, waiting,
// when wait is set, which also shuts the pipeline down).
func (e *Encoder) drainPipe(out []Packet, wait bool) ([]Packet, error) {
	p := e.pipe
	n := 0
	for _, j := range p.inflight {
		if !wait {
			select {
			case <-j.done:
			default:
				goto stop
			}
		}
		pk, err := e.assembleJob(j)
		if err != nil {
			return nil, err
		}
		if j.show || j.existing {
			out = append(out, pk)
		}
		n++
	}
stop:
	p.inflight = append(p.inflight[:0], p.inflight[n:]...)
	if wait {
		for range len(e.cores[:e.frameThreads()]) {
			<-p.free
		}
		for _, c := range e.cores[:e.frameThreads()] {
			c.setThreads(e.workerThreads())
			c.setTokens(nil)
		}
		e.pipe = nil
	}
	return out, nil
}
