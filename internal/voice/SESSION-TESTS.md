# Voice control contract and acceptance

The authenticated Android loopback probe exercises the process-local control
contract over HTTP without streaming audio. The separate hands-free path uses
the same control lifetime and authenticated, ordered WAV turns. See
android/VOICE-LIFECYCLE.md for the host and device checks. Bind Start to an authenticated, explicitly initiated UI admission on
the chosen runner, not to an untrusted request flag. Keep one audio worker
per generation. Observe is status only. Closing the audio transport stops the
generation; reopening an Android activity or reconnecting a transport may
not silently start another call. Deny mismatched principals and runners
without distinguishing missing resources. Stop cancels the current
generation before the next one can be admitted.

On physical Pixel only, start a synthetic Sol Notes foreground recording.
Invoke the default Android assistant, but do not tap to talk: Notes must
still record and Raygent must not acquire the microphone, show a mic
indicator of its own, or start its voice service. Then separately try
explicit Raygent tap-to-talk while recording. Android audio contention can
affect the two apps; report actual behavior independently and do not
attribute it to merely invoking the assistant. No personal recording is
needed; use a disposable test memo. Delete the test memo manually after
checking. Repeat Home/lock and exact Stop separately with an intentional
Raygent call. No device results are implied by the Go state tests.
