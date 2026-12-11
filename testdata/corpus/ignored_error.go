package examples

import "os"

func ignored(path string) {
	f, _ := os.Open(path)
	defer f.Close()
	f.Read(nil)
}
