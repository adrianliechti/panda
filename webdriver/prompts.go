package webdriver

func (ss *Session) currentPrompt() (*pageState, *prompt, error) {
	w, _, err := ss.current()
	if err != nil {
		return nil, nil, err
	}
	pr := w.ps.openPrompt()
	if pr == nil {
		return nil, nil, errorf(errNoSuchAlert, "no such alert")
	}
	return w.ps, pr, nil
}

func dismissAlert(_ *Server, ss *Session, _ *request) (any, error) {
	ps, _, err := ss.currentPrompt()
	if err != nil {
		return nil, err
	}
	return nil, ps.answer(false)
}

func acceptAlert(_ *Server, ss *Session, _ *request) (any, error) {
	ps, _, err := ss.currentPrompt()
	if err != nil {
		return nil, err
	}
	return nil, ps.answer(true)
}

func alertText(_ *Server, ss *Session, _ *request) (any, error) {
	_, pr, err := ss.currentPrompt()
	if err != nil {
		return nil, err
	}
	return pr.message, nil
}

func sendAlertText(_ *Server, ss *Session, r *request) (any, error) {
	text, err := r.str("text")
	if err != nil {
		return nil, err
	}
	ps, pr, err := ss.currentPrompt()
	if err != nil {
		return nil, err
	}
	if pr.typ != "prompt" {
		return nil, errorf(errElementNotInteractable, "element not interactable: user prompt of type %s takes no text", pr.typ)
	}
	ps.mu.Lock()
	pr.text = &text
	ps.mu.Unlock()
	return nil, nil
}
