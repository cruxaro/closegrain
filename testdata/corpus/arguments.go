package examples

import "os"

func closeThenRead(a, b *os.File) {
	a.Close()
	b.Read(nil)
}

func sameFile(f *os.File) {
	closeThenRead(f, f)
}
