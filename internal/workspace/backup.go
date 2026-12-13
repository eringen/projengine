package workspace

import (
	"encoding/json"
	"os"
)

func writeBackup(f *os.File, v any) error {
	err := json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
