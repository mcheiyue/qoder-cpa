package main

import (
	"bytes"
	"sync/atomic"
)

const paidContinueConfigKey = "continue_with_credits"

var continueWithCredits atomic.Bool

func configurePlugin(configYAML []byte) {
	continueWithCredits.Store(yamlBool(configYAML, paidContinueConfigKey))
}

func yamlBool(raw []byte, key string) bool {
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		prefix := append([]byte(key), ':')
		if !bytes.HasPrefix(line, prefix) {
			continue
		}
		value := bytes.TrimSpace(bytes.TrimPrefix(line, prefix))
		return bytes.Equal(value, []byte("true"))
	}
	return false
}
