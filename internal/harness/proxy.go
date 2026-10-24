package harness

import (
	"net"
	"sync"
)

// pausableProxy forwards TCP between the service and ClickHouse. While
// paused it holds every byte, so ClickHouse looks hung to the service
// without affecting other tests sharing the container.
type pausableProxy struct {
	listener net.Listener
	upstream string

	mu     sync.Mutex
	resume *sync.Cond
	paused bool
	conns  map[net.Conn]struct{}
	closed bool
}

func startProxy(upstream string) (*pausableProxy, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &pausableProxy{listener: l, upstream: upstream, conns: map[net.Conn]struct{}{}}
	p.resume = sync.NewCond(&p.mu)
	go p.serve()
	return p, nil
}

func (p *pausableProxy) port() int { return p.listener.Addr().(*net.TCPAddr).Port }

func (p *pausableProxy) serve() {
	for {
		down, err := p.listener.Accept()
		if err != nil {
			return
		}
		go p.forward(down)
	}
}

func (p *pausableProxy) forward(down net.Conn) {
	up, err := net.Dial("tcp", p.upstream)
	if err != nil {
		_ = down.Close()
		return
	}
	if !p.track(down, up) {
		return
	}
	var wg sync.WaitGroup
	wg.Go(func() { p.copy(up, down) })
	wg.Go(func() { p.copy(down, up) })
	wg.Wait()
	p.untrack(down, up)
}

func (p *pausableProxy) copy(dst, src net.Conn) {
	defer func() { _ = dst.Close(); _ = src.Close() }()
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			p.awaitResume()
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *pausableProxy) awaitResume() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.paused && !p.closed {
		p.resume.Wait()
	}
}

func (p *pausableProxy) setPaused(paused bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.paused = paused
	p.resume.Broadcast()
}

func (p *pausableProxy) track(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		for _, c := range conns {
			_ = c.Close()
		}
		return false
	}
	for _, c := range conns {
		p.conns[c] = struct{}{}
	}
	return true
}

func (p *pausableProxy) untrack(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range conns {
		delete(p.conns, c)
	}
}

func (p *pausableProxy) close() {
	p.mu.Lock()
	p.closed = true
	p.resume.Broadcast()
	for c := range p.conns {
		_ = c.Close()
	}
	p.mu.Unlock()
	_ = p.listener.Close()
}

// PauseClickHouse stops all traffic between the service and ClickHouse:
// inserts hang until ResumeClickHouse. The harness resumes before it stops
// the service.
func (h *Harness) PauseClickHouse() { h.proxy.setPaused(true) }

// ResumeClickHouse lets held and new traffic through again.
func (h *Harness) ResumeClickHouse() { h.proxy.setPaused(false) }
