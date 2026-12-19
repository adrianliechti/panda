package browser

import (
	"strconv"
	"sync"

	"github.com/adrianliechti/scout/js"
)

// HandleTable maps remote object ids (as used by CDP) to JavaScript values
// of one context.
type HandleTable struct {
	mu     sync.Mutex
	seq    int
	byID   map[string]js.Value
	groups map[string][]string
	ids    map[*js.Object]string
}

func newHandleTable() *HandleTable {
	return &HandleTable{byID: map[string]js.Value{}, groups: map[string][]string{}, ids: map[*js.Object]string{}}
}

// Add registers v and returns its id; the same object gets the same id.
func (h *HandleTable) Add(ctxID int64, v js.Value, group string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if o, ok := asObj(v); ok {
		if id, ok := h.ids[o]; ok {
			return id
		}
	}
	h.seq++
	id := strconv.FormatInt(ctxID, 10) + "." + strconv.Itoa(h.seq)
	h.byID[id] = v
	if o, ok := asObj(v); ok {
		h.ids[o] = id
	}
	if group != "" {
		h.groups[group] = append(h.groups[group], id)
	}
	return id
}

// Get looks up a value by id.
func (h *HandleTable) Get(id string) (js.Value, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.byID[id]
	return v, ok
}

// Release forgets one id.
func (h *HandleTable) Release(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if v, ok := h.byID[id]; ok {
		if o, ok := asObj(v); ok {
			delete(h.ids, o)
		}
	}
	delete(h.byID, id)
}

// ReleaseGroup forgets all ids of a group.
func (h *HandleTable) ReleaseGroup(group string) {
	h.mu.Lock()
	ids := h.groups[group]
	delete(h.groups, group)
	h.mu.Unlock()
	for _, id := range ids {
		h.Release(id)
	}
}
