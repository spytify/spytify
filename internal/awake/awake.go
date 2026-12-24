// Package awake keeps the computer from going to sleep by itself while a
// session records. The screen may still turn off and lock. It does not stop
// a sleep the user asks for, nor most laptops from sleeping with the lid
// closed.
//
// Everything held is the process's own: the system lets go of it when
// spytifyd exits or crashes.
package awake
