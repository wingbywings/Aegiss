package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// JevInstance is private persisted configuration. HTTP handlers expose a
// separate projection so neither the API key nor proxy credentials leave here.
type JevInstance struct {
	ID                                  string
	Revision                            int
	Name, BaseURL, Model, APIKey, Proxy string
}

const jevFile = ".approval-jev.enc"

func (f File) jevAAD() []byte {
	return []byte("aegiss/approval-jev/v1\x00" + f.Instance)
}

func (f File) LoadJev() ([]JevInstance, error) {
	if f.Dir == "" || f.Instance == "" {
		return nil, errors.New("missing instance identity")
	}
	data, err := os.ReadFile(filepath.Join(f.Dir, jevFile))
	if errors.Is(err, os.ErrNotExist) {
		return []JevInstance{}, nil
	}
	if err != nil {
		return nil, err
	}
	c, err := f.cipher(false)
	if err != nil {
		return nil, err
	}
	raw, err := c.Open(nil, nil, data, f.jevAAD())
	defer clear(raw)
	var items []JevInstance
	if err != nil || json.Unmarshal(raw, &items) != nil || items == nil {
		return nil, errors.New("cannot decrypt Jev settings")
	}
	return items, nil
}

func (f File) SaveJev(items []JevInstance) error {
	if f.Dir == "" || f.Instance == "" || items == nil {
		return errors.New("invalid Jev settings")
	}
	c, err := f.cipher(true)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	defer clear(raw)
	return writePrivate(filepath.Join(f.Dir, jevFile), c.Seal(nil, nil, raw, f.jevAAD()), false)
}
