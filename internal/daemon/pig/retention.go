package pig

func (r *Runtime) acquireConversation(id string) (*engine, *conversation, func(), error) {
	e, release, err := r.acquire()
	if err != nil {
		return nil, nil, release, err
	}
	c, err := e.get(id)
	if err != nil {
		return e, nil, release, err
	}
	c.lifetime.RLock()
	return e, c, func() { c.lifetime.RUnlock(); release() }, nil
}
