package stdio

// fionread is FIONREAD, which golang.org/x/sys/unix doesn't name on darwin.
const fionread = 0x4004667f // _IOR('f', 127, int)
