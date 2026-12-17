package store

const ProtectedStorage = false

func transform(_ []byte, _ bool) ([]byte, error) { return nil, ErrProtection }
