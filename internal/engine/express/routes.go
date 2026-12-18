package express

import "time"

func (s *Service) projectLocked(id string) string {
	for range len(s.aliases) {
		if canonical := s.aliases[id]; canonical != "" {
			id = canonical
		} else {
			break
		}
	}
	return id
}

func containsNode(nodes []Node, uri string) bool {
	for _, n := range nodes {
		if n.URI == uri {
			return true
		}
	}
	return false
}

// chooseLocked 轮换至下一个节点，或为新项目选择当前绑定数最少的节点。
func (s *Service) chooseLocked(nodes []Node, previous string) Node {
	if previous != "" {
		for i, n := range nodes {
			if n.URI == previous {
				return nodes[(i+1)%len(nodes)]
			}
		}
	}
	loads := map[string]int{}
	for _, p := range s.projects {
		loads[p.node.URI]++
	}
	best := s.nextNode % len(nodes)
	for offset := 0; offset < len(nodes); offset++ {
		i := (s.nextNode + offset) % len(nodes)
		if loads[nodes[i].URI] < loads[nodes[best].URI] {
			best = i
		}
	}
	s.nextNode = (best + 1) % len(nodes)
	return nodes[best]
}

func (s *Service) touchLocked(p *projectRoute) {
	s.activity++
	p.activity = s.activity
	p.state.LastActive = time.Now().UnixMilli()
}

func (s *Service) hasProjectLocked(uri string) bool {
	for _, p := range s.projects {
		if p.node.URI == uri {
			return true
		}
	}
	return false
}

func (s *Service) rotateLocked(p *projectRoute, nodes []Node) (bool, string) {
	next := s.chooseLocked(nodes, p.node.URI)
	if next.URI == p.node.URI {
		return false, ""
	}
	previous := p.node.URI
	p.node = next
	p.generation++
	p.state.NodeName = next.Name
	p.state.Consecutive429 = 0
	p.state.Switches++
	var staleURI string
	if s.ownsPool && !s.hasProjectLocked(previous) {
		staleURI = previous
	}
	return true, staleURI
}

// SwitchIfCurrent 仅在项目当前仍绑定于 previous 节点时将其切换至下一个节点。
func (s *Service) SwitchIfCurrent(project, previous string) error {
	nodes := s.nodes()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errServiceClosed
	}
	p := s.projects[s.projectLocked(project)]
	if p == nil || p.node.URI != previous || len(nodes) < 2 {
		s.mu.Unlock()
		return nil
	}
	_, staleURI := s.rotateLocked(p, nodes)
	s.touchLocked(p)
	s.mu.Unlock()
	if staleURI != "" {
		s.pool.evictIfIdle(staleURI)
	}
	return nil
}

// learn 从上游响应中记录项目别名到规范项目 ID 的映射并继承路由状态。
func (s *Service) learn(old, id string, seed Node) string {
	s.mu.Lock()
	var staleURI string
	id = s.projectLocked(id)
	old = s.projectLocked(old)
	if old != "" && old != id {
		if p := s.projects[old]; p != nil {
			if s.projects[id] == nil {
				delete(s.projects, old)
				p.state.ProjectID = id
				s.projects[id] = p
			} else {
				delete(s.projects, old)
				if s.ownsPool && !s.hasProjectLocked(p.node.URI) {
					staleURI = p.node.URI
				}
			}
			s.aliases[old] = id
		}
	}
	if s.projects[id] == nil && seed.URI != "" {
		s.projects[id] = &projectRoute{node: seed, state: ProjectState{ProjectID: id, NodeName: seed.Name}, generation: 1}
	}
	if p := s.projects[id]; p != nil {
		s.touchLocked(p)
	}
	s.mu.Unlock()
	if staleURI != "" {
		s.pool.evictIfIdle(staleURI)
	}
	return id
}

func (s *Service) acquire(project string, bootstrap Node) (*route, string, uint64, error) {
	return s.acquireWithMode(project, bootstrap, "")
}

func (s *Service) acquireWithMode(project string, bootstrap Node, tlsProfile string) (*route, string, uint64, error) {
	nodes := s.nodes()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, project, 0, errServiceClosed
	}
	if len(nodes) == 0 {
		s.mu.Unlock()
		return nil, project, 0, ErrNoNodes
	}
	project = s.projectLocked(project)
	generation := uint64(0)
	node := bootstrap
	var staleURI string
	if project != "" {
		p := s.projects[project]
		if p == nil {
			node = s.chooseLocked(nodes, "")
			p = &projectRoute{node: node, generation: 1, state: ProjectState{ProjectID: project, NodeName: node.Name}}
			s.projects[project] = p
		}
		if !containsNode(nodes, p.node.URI) {
			_, staleURI = s.rotateLocked(p, nodes)
		}
		s.touchLocked(p)
		p.state.Attempts++
		node = p.node
		generation = p.generation
	} else if !containsNode(nodes, node.URI) {
		node = s.chooseLocked(nodes, "")
	}
	s.mu.Unlock()
	if staleURI != "" {
		s.pool.evictIfIdle(staleURI)
	}
	r, err := s.pool.acquireWithMode(node, s.opts.Direct, s.opts.Dialer, tlsProfile, s.opts.InsecureSkipVerify)
	return r, project, generation, err
}

func (s *Service) acquireContinuationWithMode(project string, node Node, tlsProfile string) (*route, string, uint64, error) {
	if node.URI == "" && !s.opts.Direct {
		return s.acquireWithMode(project, Node{}, tlsProfile)
	}
	if s.opts.Direct && node.URI == "" {
		node = Node{URI: directNodeURI, Name: "直连"}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, project, 0, errServiceClosed
	}
	s.mu.Unlock()
	r, err := s.pool.acquireWithMode(node, s.opts.Direct, s.opts.Dialer, tlsProfile, s.opts.InsecureSkipVerify)
	return r, project, 0, err
}

func (s *Service) release(r *route) {
	if r == nil || r.shared == nil {
		return
	}
	nodeURI := r.shared.nodeURI
	s.pool.release(r)
	if !s.ownsPool {
		return
	}
	s.mu.Lock()
	unbound := !s.closed && !s.hasProjectLocked(nodeURI)
	s.mu.Unlock()
	if unbound {
		s.pool.evictIfIdle(nodeURI)
	}
}
