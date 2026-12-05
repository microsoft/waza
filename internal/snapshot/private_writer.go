package snapshot

func writePrivateSnapshot(root string, data []byte) (string, error) {
	return writePrivateSnapshotWithHooks(root, data, privateWriterHooks{})
}
