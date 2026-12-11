package examples

import "os"

func asynchronous(f *os.File) {
	go f.Close()
}
