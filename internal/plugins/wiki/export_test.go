package wiki

func SetBeforeRootOpen(f func(rel string)) { beforeRootOpen = f }
