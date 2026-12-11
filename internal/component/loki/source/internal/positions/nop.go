package positions

var _ Positions = (*Nop)(nil)

func NewNop() *Nop {
	return &Nop{}
}

type Nop struct{}

func (n *Nop) Has(path string, labels string) bool { return false }

func (n *Nop) Get(path string, labels string) (int64, error) { return 0, nil }

func (n *Nop) GetString(path string, labels string) string { return "" }

func (n *Nop) Put(path string, labels string, pos int64) {}

func (n *Nop) PutString(path string, labels string, pos string) {}

func (n *Nop) Remove(path string, labels string) {}

func (n *Nop) RemoveIf(drop func(Entry) bool) {}

func (n *Nop) Stop() {}
