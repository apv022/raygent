# Android voice lifecycle

The native foreground service owns audio resources and the Stop notification.
The authenticated activity WebView still coordinates speech turns with the
selected Raygent runner. A foreground call can continue after Home or lock
only while that renderer remains available. Task removal, renderer death,
or a missing response ends the call. Android must not silently start another
microphone session. The service reports ready only after native playback and
capture devices initialize; ready does not imply that a remote turn connected.

## Next seam: make task removal independent of the renderer

Keep the backend local and authenticated. After a visible, explicit start,
hand the service one opaque call ID for the selected runner, not credentials
or broad action grants. A sole owner must be able to open the bounded audio
stream, read ordered state events, drop buffered output on interrupt, and end
idempotently by ID. A renderer may attach as a status consumer on reopen;
reattaching must not start another microphone or switch runners. An expired,
revoked, wrong-runner, wrong-owner or missing session yields terminal status.
A process restart must not revive recording. No new network listener or
external caller authority is needed for this seam.

Verify on the physical Pixel separately: select the default assistant, invoke
from two apps, deny microphone, start and finish an explicit call, Home then
lock and unlock, reconnect to the same runner, handle a Bluetooth route
change, swipe away, revoke microphone or the notification channel, and
force-stop. Check that the persistent notification ends the exact current
call, no stale notification affects another call, and no capture resumes
without another explicit start. The host-side VoiceStartTest tests command
classification only; the emulator assist test covers the launch gateway only.
