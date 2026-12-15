package cdp

func init() {
	handlers["Target.setDiscoverTargets"] = targetSetDiscover
	handlers["Target.setAutoAttach"] = targetSetAutoAttach
	handlers["Target.getTargets"] = func(r *request) (any, error) {
		infos := []any{}
		for _, t := range r.s.conn.srv.targets() {
			infos = append(infos, t.info())
		}
		return map[string]any{"targetInfos": infos}, nil
	}
	handlers["Target.getTargetInfo"] = func(r *request) (any, error) {
		var p struct{ TargetID string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		srv := r.s.conn.srv
		if p.TargetID == "" && r.s.target != nil {
			return map[string]any{"targetInfo": r.s.target.info()}, nil
		}
		if p.TargetID == "" || p.TargetID == srv.id {
			return map[string]any{"targetInfo": map[string]any{
				"targetId": srv.id, "type": "browser", "title": "", "url": "", "attached": true, "canAccessOpener": false,
			}}, nil
		}
		t := srv.target(p.TargetID)
		if t == nil {
			return nil, invalidParams("No target with given id found")
		}
		return map[string]any{"targetInfo": t.info()}, nil
	}
	handlers["Target.createTarget"] = func(r *request) (any, error) {
		var p struct {
			URL              string
			BrowserContextID string
		}
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		srv := r.s.conn.srv
		bctx := p.BrowserContextID
		if bctx == srv.defCtx {
			bctx = ""
		}
		if bctx != "" {
			srv.mu.Lock()
			ok := srv.bctxs[bctx]
			srv.mu.Unlock()
			if !ok {
				return nil, serverError("Failed to find browser context with id " + bctx)
			}
		}
		t := srv.createTarget(p.URL, bctx)
		return map[string]any{"targetId": t.id}, nil
	}
	handlers["Target.closeTarget"] = func(r *request) (any, error) {
		var p struct{ TargetID string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		srv := r.s.conn.srv
		t := srv.target(p.TargetID)
		if t == nil {
			return nil, invalidParams("No target with given id found")
		}
		go srv.closeTarget(t)
		return map[string]any{"success": true}, nil
	}
	handlers["Target.attachToTarget"] = func(r *request) (any, error) {
		var p struct{ TargetID string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		t := r.s.conn.srv.target(p.TargetID)
		if t == nil {
			return nil, invalidParams("No target with given id found")
		}
		s := r.s.conn.attach(r.s, t, false)
		return map[string]any{"sessionId": s.id}, nil
	}
	handlers["Target.attachToBrowserTarget"] = func(r *request) (any, error) {
		s := r.s.conn.newSession(randomID(), nil)
		return map[string]any{"sessionId": s.id}, nil
	}
	handlers["Target.detachFromTarget"] = func(r *request) (any, error) {
		var p struct{ SessionID, TargetID string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		c := r.s.conn
		c.mu.Lock()
		s := c.sessions[p.SessionID]
		if s == nil && p.TargetID != "" {
			for _, x := range c.sessions {
				if x.target != nil && x.target.id == p.TargetID {
					s = x
					break
				}
			}
		}
		c.mu.Unlock()
		if s == nil {
			return nil, invalidParams("No session with given id")
		}
		s.detach()
		tid := ""
		if s.target != nil {
			tid = s.target.id
		}
		r.s.event("Target.detachedFromTarget", map[string]any{"sessionId": s.id, "targetId": tid})
		return nil, nil
	}
	handlers["Target.activateTarget"] = func(r *request) (any, error) { return nil, nil }
	handlers["Target.getBrowserContexts"] = func(r *request) (any, error) {
		srv := r.s.conn.srv
		srv.mu.Lock()
		ids := []string{}
		for id := range srv.bctxs {
			ids = append(ids, id)
		}
		srv.mu.Unlock()
		return map[string]any{"browserContextIds": ids, "defaultBrowserContextId": srv.defCtx}, nil
	}
	handlers["Target.createBrowserContext"] = func(r *request) (any, error) {
		srv := r.s.conn.srv
		id := randomID()
		srv.mu.Lock()
		srv.bctxs[id] = true
		srv.mu.Unlock()
		return map[string]any{"browserContextId": id}, nil
	}
	handlers["Target.disposeBrowserContext"] = func(r *request) (any, error) {
		var p struct{ BrowserContextID string }
		if err := r.decode(&p); err != nil {
			return nil, err
		}
		srv := r.s.conn.srv
		srv.mu.Lock()
		ok := srv.bctxs[p.BrowserContextID]
		delete(srv.bctxs, p.BrowserContextID)
		srv.mu.Unlock()
		if !ok {
			return nil, serverError("Failed to find context with id " + p.BrowserContextID)
		}
		for _, t := range srv.targets() {
			if t.bctx == p.BrowserContextID {
				srv.closeTarget(t)
			}
		}
		return nil, nil
	}
	handlers["Target.sendMessageToTarget"] = func(r *request) (any, error) {
		return nil, serverError("Target.sendMessageToTarget is not supported; use flattened sessions")
	}

	handlers["Browser.getVersion"] = func(r *request) (any, error) {
		return map[string]any{
			"protocolVersion": "1.3",
			"product":         r.s.conn.srv.product(),
			"revision":        "@panda",
			"userAgent":       r.s.conn.srv.b.Options().UserAgent,
			"jsVersion":       "panda/js",
		}, nil
	}
	handlers["Browser.close"] = func(r *request) (any, error) {
		srv := r.s.conn.srv
		go func() {
			for _, t := range srv.targets() {
				srv.closeTarget(t)
			}
		}()
		return nil, nil
	}
	handlers["Browser.getWindowForTarget"] = func(r *request) (any, error) {
		o := r.s.conn.srv.b.Options()
		return map[string]any{"windowId": 1, "bounds": map[string]any{
			"left": 0, "top": 0, "width": o.ViewportWidth, "height": o.ViewportHeight, "windowState": "normal",
		}}, nil
	}
	handlers["Browser.getWindowBounds"] = func(r *request) (any, error) {
		o := r.s.conn.srv.b.Options()
		return map[string]any{"bounds": map[string]any{
			"left": 0, "top": 0, "width": o.ViewportWidth, "height": o.ViewportHeight, "windowState": "normal",
		}}, nil
	}
	handlers["Browser.getBrowserCommandLine"] = func(r *request) (any, error) {
		return map[string]any{"arguments": []string{}}, nil
	}
	handlers["Browser.grantPermissions"] = func(r *request) (any, error) { return nil, nil }
	handlers["Browser.resetPermissions"] = func(r *request) (any, error) { return nil, nil }
	handlers["SystemInfo.getInfo"] = func(r *request) (any, error) {
		return map[string]any{"gpu": map[string]any{"devices": []any{}, "driverBugWorkarounds": []any{},
			"videoDecoding": []any{}, "videoEncoding": []any{}}, "modelName": "", "modelVersion": "", "commandLine": ""}, nil
	}
}

func targetSetDiscover(r *request) (any, error) {
	var p struct{ Discover bool }
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	c := r.s.conn
	if r.s.target != nil {
		return nil, nil
	}
	c.mu.Lock()
	was := c.discover
	c.discover = p.Discover
	c.mu.Unlock()
	if p.Discover && !was {
		for _, t := range c.srv.targets() {
			r.s.event("Target.targetCreated", map[string]any{"targetInfo": t.info()})
		}
	}
	return nil, nil
}

func targetSetAutoAttach(r *request) (any, error) {
	var p struct {
		AutoAttach             bool
		WaitForDebuggerOnStart bool
	}
	if err := r.decode(&p); err != nil {
		return nil, err
	}
	if r.s.target != nil {
		// Page sessions: panda has no child targets (iframes, workers).
		return nil, nil
	}
	c := r.s.conn
	c.mu.Lock()
	c.autoAttach = p.AutoAttach
	c.waitForDebugger = p.WaitForDebuggerOnStart
	attached := map[*target]bool{}
	for _, s := range c.sessions {
		if s.target != nil {
			attached[s.target] = true
		}
	}
	c.mu.Unlock()
	if p.AutoAttach {
		for _, t := range c.srv.targets() {
			if !attached[t] {
				c.attach(r.s, t, p.WaitForDebuggerOnStart)
			}
		}
	}
	return nil, nil
}
