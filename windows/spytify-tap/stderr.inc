// Lines of wmain in main.cpp, which includes this file where they were,
// before it reads its arguments. internal/capture/tapoutput_windows_test.go
// runs them in a program of its own whose stderr is a pipe, as spytifyd
// starts the helper (#806).
  // MSVCRT buffers stderr when it is a pipe: spytifyd would read nothing
  // until the helper exits, and nothing at all when it is killed.
  setvbuf(stderr, nullptr, _IONBF, 0);
