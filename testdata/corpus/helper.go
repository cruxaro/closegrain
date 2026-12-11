package examples

import "os"

func closeFile(f *os.File) { f.Close() }

func helper(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	closeFile(f)
	f.Stat()
	return nil
}
