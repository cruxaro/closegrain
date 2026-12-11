package examples

import "os"

func safe(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	f.Stat()
	return nil
}
