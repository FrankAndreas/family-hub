package pictures

// WhileProcessing runs f inside the processing slot of every Process from now on, until the returned restore.
func WhileProcessing(f func()) (restore func()) {
	whileProcessing = f
	return func() { whileProcessing = nil }
}

// AfterProcessing replaces what runs after each picture (giving the freed C memory back), until the returned restore.
// held: whether the processing slot was still held then.
func AfterProcessing(f func(held bool)) (restore func()) {
	old := release
	release = func() { f(len(slot) == 1) }
	return func() { release = old }
}
