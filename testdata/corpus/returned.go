package examples

import files "os"

func acquire(path string) (*files.File, error) {
	return files.Open(path)
}

func transfer(path string) error {
	f, err := acquire(path)
	if err != nil {
		return err
	}
	return f.Close()
}
