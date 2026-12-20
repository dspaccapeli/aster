package driver

// SetAfterLinkRename makes f run right after each link's program is renamed into place, until the returned func runs.
func SetAfterLinkRename(f func(out string)) (restore func()) {
	afterLinkRename = f
	return func() { afterLinkRename = nil }
}
