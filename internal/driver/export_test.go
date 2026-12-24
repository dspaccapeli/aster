package driver

// SetAfterLinkRename makes f run right after each link's program is renamed into place, until the returned func runs.
func SetAfterLinkRename(f func(out string)) (restore func()) {
	afterLinkRename = f
	return func() { afterLinkRename = nil }
}

// HidePkgConfig makes the build find no pkg-config until the returned func runs.
func HidePkgConfig() (restore func()) {
	pkgConfigTool = "aster-test-no-pkg-config"
	return func() { pkgConfigTool = "pkg-config" }
}
