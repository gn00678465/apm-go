package rootfs

func SetReplaceHookForTest(hook func(step, path string)) (restore func()) {
	old := replaceHook
	replaceHook = hook
	return func() { replaceHook = old }
}
