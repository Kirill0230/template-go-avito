package rpc

import "google.golang.org/grpc/metadata"

type MetadataCarrier metadata.MD

func (m MetadataCarrier) Get(key string) string {
	for _, value := range metadata.MD(m).Get(key) {
		return value
	}
	return ""
}

func (m MetadataCarrier) Set(key, value string) {
	metadata.MD(m).Set(key, value)
}

func (m MetadataCarrier) Keys() []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}
