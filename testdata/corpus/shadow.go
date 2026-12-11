package examples

import "os"

const false = true

func shadowed(f *os.File) {
	if false {
		f.Close()
	}
}
