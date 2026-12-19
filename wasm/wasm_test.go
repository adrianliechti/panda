package wasm

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// unitBytes imports host (i32) -> i32 and a tag (i32), and has a shared
// memory; up and down call host, which may call back; twice calls it two
// times; rethrow and catch catch what host throws; rec recurses without
// end, spin loops without end; wait, notify, add and cas8 are atomics on
// the memory (unit.wat in the history of this file).
var unitBytes = []byte{0, 97, 115, 109, 1, 0, 0, 0, 1, 29, 6, 96, 1, 127, 1, 127, 96, 1, 127, 0, 96, 0, 0, 96, 2, 127, 126, 1, 127, 96, 0, 1, 127, 96, 2, 127, 127, 1, 127, 2, 23, 2, 3, 101, 110, 118, 4, 104, 111, 115, 116, 0, 0, 3, 101, 110, 118, 3, 116, 97, 103, 4, 0, 1, 3, 12, 11, 0, 0, 0, 0, 0, 0, 2, 3, 4, 0, 5, 5, 4, 1, 3, 1, 1, 7, 87, 12, 3, 109, 101, 109, 2, 0, 2, 117, 112, 0, 1, 4, 100, 111, 119, 110, 0, 2, 5, 116, 119, 105, 99, 101, 0, 3, 7, 114, 101, 116, 104, 114, 111, 119, 0, 4, 5, 99, 97, 116, 99, 104, 0, 5, 3, 114, 101, 99, 0, 6, 4, 115, 112, 105, 110, 0, 7, 4, 119, 97, 105, 116, 0, 8, 6, 110, 111, 116, 105, 102, 121, 0, 9, 3, 97, 100, 100, 0, 10, 4, 99, 97, 115, 56, 0, 11, 10, 152, 1, 11, 6, 0, 32, 0, 16, 0, 11, 21, 0, 32, 0, 69, 4, 127, 65, 0, 5, 32, 0, 65, 1, 107, 16, 0, 65, 1, 106, 11, 11, 14, 0, 32, 0, 16, 0, 32, 0, 65, 1, 106, 16, 0, 106, 11, 18, 0, 2, 105, 31, 64, 1, 3, 0, 32, 0, 16, 0, 15, 11, 0, 11, 10, 11, 21, 0, 2, 127, 31, 64, 1, 0, 0, 0, 32, 0, 16, 0, 15, 11, 0, 11, 65, 1, 106, 11, 9, 0, 32, 0, 65, 1, 106, 16, 6, 11, 7, 0, 3, 64, 12, 0, 11, 11, 12, 0, 65, 0, 32, 0, 32, 1, 254, 1, 2, 0, 11, 10, 0, 65, 0, 65, 1, 254, 0, 2, 0, 11, 10, 0, 65, 4, 32, 0, 254, 30, 2, 0, 11, 12, 0, 65, 9, 32, 0, 32, 1, 254, 74, 0, 0, 11}

type unitEnv struct {
	in   *Instance
	tag  *Tag
	host func(t *Thread, x uint32) (uint32, error)
}

func newUnit(t *testing.T) *unitEnv {
	t.Helper()
	m, err := Compile(unitBytes)
	if err != nil {
		t.Fatal(err)
	}
	u := &unitEnv{tag: NewTag([]ValType{I32})}
	host := NewHostFunc(FuncType{Params: []ValType{I32}, Results: []ValType{I32}}, func(t *Thread, stack []uint64) error {
		r, err := u.host(t, uint32(stack[0]))
		stack[0] = uint64(r)
		return err
	})
	u.in, err = m.Instantiate([]Extern{host, u.tag}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (u *unitEnv) fn(name string) *Func { return u.in.Export(name).(*Func) }

// TestNestedCalls calls back into code from a host function, deep enough
// that the thread's stack moves.
func TestNestedCalls(t *testing.T) {
	u := newUnit(t)
	th := NewThread()
	down := u.fn("down")
	u.host = func(t *Thread, x uint32) (uint32, error) {
		r, err := t.Call(down, uint64(x))
		if err != nil {
			return 0, err
		}
		return uint32(r[0]), nil
	}
	r, err := th.Call(u.fn("up"), 3000)
	if err != nil || r[0] != 3000 {
		t.Fatalf("up(3000) = %v, %v", r, err)
	}
}

// TestSuspend suspends a thread in a host function twice and resumes it.
func TestSuspend(t *testing.T) {
	u := newUnit(t)
	var seen []uint32
	u.host = func(t *Thread, x uint32) (uint32, error) {
		if !t.CanSuspend() {
			return x * 10, nil
		}
		seen = append(seen, x)
		return 0, ErrSuspend
	}
	th := NewThread()
	_, err := th.Start(u.fn("twice"), 4)
	if err != ErrSuspended || !th.Suspended() {
		t.Fatalf("Start: %v", err)
	}
	// a call on another thread meanwhile cannot suspend
	if r, err := NewThread().Call(u.fn("twice"), 1); err != nil || r[0] != 30 {
		t.Fatalf("twice(1) = %v, %v", r, err)
	}
	if _, err := th.Resume([]uint64{100}, nil); err != ErrSuspended {
		t.Fatalf("Resume: %v", err)
	}
	r, err := th.Resume([]uint64{200}, nil)
	if err != nil || r[0] != 300 || len(seen) != 2 || seen[0] != 4 || seen[1] != 5 {
		t.Fatalf("twice(4) = %v, %v; seen %v", r, err, seen)
	}
	// an exception that resumes the thread
	_, err = th.Start(u.fn("catch"), 1)
	if err != ErrSuspended {
		t.Fatalf("Start: %v", err)
	}
	r, err = th.Resume(nil, &Exception{Tag: u.tag, Payload: []uint64{41}})
	if err != nil || r[0] != 42 {
		t.Fatalf("catch after resume = %v, %v", r, err)
	}
}

// TestHostExceptions throws from a host function: code catches the
// exception of its tag, and throws one it caught again as it is.
func TestHostExceptions(t *testing.T) {
	u := newUnit(t)
	exc := &Exception{Tag: u.tag, Payload: []uint64{7}}
	u.host = func(*Thread, uint32) (uint32, error) { return 0, exc }
	th := NewThread()
	if r, err := th.Call(u.fn("catch"), 0); err != nil || r[0] != 8 {
		t.Fatalf("catch = %v, %v", r, err)
	}
	if _, err := th.Call(u.fn("rethrow"), 0); err != exc {
		t.Fatalf("rethrow: %v", err)
	}
	other := errors.New("uncatchable")
	u.host = func(*Thread, uint32) (uint32, error) { return 0, other }
	if _, err := th.Call(u.fn("catch"), 0); err != other {
		t.Fatalf("catch of another error: %v", err)
	}
}

// TestLimits traps on recursion without end and stops a loop without end.
func TestLimits(t *testing.T) {
	u := newUnit(t)
	th := NewThread()
	var tr *Trap
	if _, err := th.Call(u.fn("rec"), 0); !errors.As(err, &tr) || tr.Code != TrapStackExhausted {
		t.Fatalf("rec: %v", err)
	}
	stop := errors.New("stop")
	deadline := time.Now().Add(50 * time.Millisecond)
	th.Interrupt = func() error {
		if time.Now().After(deadline) {
			return stop
		}
		return nil
	}
	if _, err := th.Call(u.fn("spin")); err != stop {
		t.Fatalf("spin: %v", err)
	}
	// the thread is usable after both
	th.Interrupt = nil
	u.host = func(_ *Thread, x uint32) (uint32, error) { return x + 1, nil }
	if r, err := th.Call(u.fn("up"), 1); err != nil || r[0] != 2 {
		t.Fatalf("up = %v, %v", r, err)
	}
}

// TestAtomics waits and notifies on a shared memory across goroutines.
func TestAtomics(t *testing.T) {
	u := newUnit(t)
	th := NewThread()
	var tr *Trap
	if _, err := th.Call(u.fn("wait"), 0, 0); !errors.As(err, &tr) || tr.Code != TrapWaitNotAllowed {
		t.Fatalf("wait on a thread that may not block: %v", err)
	}
	th.CanBlock = true
	if r, err := th.Call(u.fn("wait"), 1, 0); err != nil || r[0] != 1 {
		t.Fatalf("wait for another value = %v, %v", r, err)
	}
	if r, err := th.Call(u.fn("wait"), 0, uint64(time.Millisecond)); err != nil || r[0] != 2 {
		t.Fatalf("wait that times out = %v, %v", r, err)
	}
	done := make(chan []uint64)
	go func() {
		w := NewThread()
		w.CanBlock = true
		r, _ := w.Call(u.fn("wait"), 0, ^uint64(0))
		done <- r
	}()
	for {
		r, _ := th.Call(u.fn("notify"))
		if r[0] == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if r := <-done; r[0] != 0 {
		t.Fatalf("notified wait = %v", r)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := NewThread()
			for range 1000 {
				w.Call(u.fn("add"), 1)
				for {
					r, _ := w.Call(u.fn("cas8"), 0, 1)
					if r[0] == 0 {
						break
					}
				}
				w.Call(u.fn("cas8"), 1, 0)
			}
		}()
	}
	wg.Wait()
	if r, _ := th.Call(u.fn("add"), 0); r[0] != 8000 {
		t.Fatalf("sum = %d", r[0])
	}
}

// TestTypeIDs checks that function types that differ have ids that do.
func TestTypeIDs(t *testing.T) {
	types := []FuncType{
		{Params: []ValType{F64, F64}},
		{Params: []ValType{F64}, Results: []ValType{F64}},
		{Results: []ValType{F64, F64}},
		{Params: []ValType{F64}},
		{Results: []ValType{F64}},
		{},
	}
	seen := map[uint32]int{}
	for i, ft := range types {
		id := typeID(ft)
		if j, ok := seen[id]; ok {
			t.Errorf("types %d and %d have id %d", j, i, id)
		}
		seen[id] = i
		if typeID(FuncType{Params: append([]ValType{}, ft.Params...), Results: append([]ValType{}, ft.Results...)}) != id {
			t.Errorf("type %d has two ids", i)
		}
	}
}
