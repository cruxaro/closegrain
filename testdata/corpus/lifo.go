package examples

import "os"

func lifo(f *os.File) {
	defer f.Close()
	defer f.Close()
}
