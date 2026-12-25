package fifo

import "testing"

func TestPopKeepsOrderAndMemory(t *testing.T) {
	q := make([]int, 0, 4)
	q = append(q, 1, 2, 3)
	for _, want := range []int{1, 2} {
		if v, ok := Pop(&q); !ok || v != want {
			t.Fatalf("Pop = %d, %v, want %d", v, ok, want)
		}
	}
	if cap(q) != 4 || len(q) != 1 || q[0] != 3 {
		t.Fatalf("queue = %v cap %d, want [3] cap 4", q, cap(q))
	}
	allocs := testing.AllocsPerRun(100, func() {
		q = append(q, 4)
		Pop(&q)
	})
	if allocs != 0 {
		t.Fatalf("%.0f allocations per push and pop", allocs)
	}
	q = q[:0]
	if _, ok := Pop(&q); ok {
		t.Fatal("Pop of an empty queue reported an element")
	}
}

func TestPopClearsTheVacatedSlot(t *testing.T) {
	a, b := new(int), new(int)
	q := []*int{a, b}
	Pop(&q)
	if full := q[:2]; full[1] != nil {
		t.Fatal("the vacated slot still holds a pointer")
	}
}
