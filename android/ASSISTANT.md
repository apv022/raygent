# Raygent as Android's digital assistant

Pick Raygent under **Settings → Apps → Default apps → Digital assistant app**. The assist gesture
(corner swipe, long-press Home or power, depending on the device) then opens a small Raygent panel
at the bottom of the screen over the current app, instead of navigating to full Chat.

When Raygent is not the selected assistant, or a launcher sends a plain `ACTION_ASSIST`, the old
path still applies: `AssistActivity` offers **Open Raygent prompt**, which opens the separate
assistant composer in Chat (`MainActivity.ACTION_FOCUS_PROMPT`). It never starts audio.

## The panel

| State | Shown as | Microphone |
| --- | --- | --- |
| Ready | "Tap Speak and ask Raygent." | off |
| Starting | spinning mark, orange ring, "Starting…" | off |
| Listening | pulsing mark, red ring, "● Microphone on" | on |
| Thinking | spinning mark, orange ring, "Thinking on *runner*…" | off |
| Speaking | breathing mark, green ring, "Speaking." | off |
| Done | "Done. The reply is in your chat." | off |
| Canceled | "Canceled. Nothing more will be sent." | off |
| Error | one sentence per cause, dark-red ring | off |
| Locked | "Unlock your phone to use Raygent." and Close only | off |

- **Speak / Cancel** is one button. Cancel stops the microphone, the request and playback at once;
  Back does the same while a turn runs, and closes the panel otherwise. Tapping outside the card
  closes it.
- **Open full Chat** opens the chat the last turn wrote to, or the assistant composer.
- The status line is an accessibility live region (assertive for errors); buttons and the mark
  have labels that say what they do ("Cancel and turn off the microphone").
- With **Remove animations** (animator duration scale off) nothing moves; states still differ by
  text and ring colour.
- Rotation only re-lays out the card (at most 560 dp wide); the state lives in `AssistSurface`,
  not in the views. Switching apps, Home, screen off or locking hides the panel or cancels the turn.

## Audio: standby vs active

- **Standby** (Raygent selected, panel not shown): the system keeps `RaygentAssistantService` bound,
  and it does nothing. No hotword or visual-query service is declared, no microphone, no network,
  no Backend. `RaygentRecognitionService` exists only because Android requires a recognizer to list
  an assistant; it answers every request with an error, never records, and is not selectable as
  the default recognizer.
- **Active**: showing the panel does not open the microphone. One tap on Speak runs one turn
  (`AssistTurn`): read the runner chosen under Settings → Run tasks on (automatic, local or unset
  is refused), open the voice lane's loopback call (`PhoneLink`: ticket → hold), capture with
  `AudioSource.VOICE_RECOGNITION` until the voice lane's onset/silence detector (`PhoneConversation`)
  closes one utterance, send it once, stop the microphone, play the reply, close the call. Over
  15 s, no speech within 8 s, a cancel or any transport error sends nothing more and never retries.
  Playback starts only after capture is closed, so the reply cannot be fed back into recognition.
- If Android silences the capture (all-zero samples for 1.5 s) the panel says so and offers full
  Chat instead of pretending to listen.
- Speech is processed on the selected runner; the panel says which.

## "What's on my screen?"

- Only what Android hands the session for this showing: `onHandleAssist` with an
  `AssistStructure`/`AssistContent`, which Android sends only when **Use text from screen** is on,
  the device policy allows screen capture and the screen isn't excluded. Raygent never asks for a
  screenshot (`setDisabledShowContext(SHOW_WITH_SCREENSHOT)`), never uses MediaProjection, an
  accessibility service, an overlay or any FLAG_SECURE workaround, and doesn't read the screen
  continuously.
- Visible text nodes are kept in memory, password/OTP/card fields dropped and counted, capped at
  6000 characters. The panel shows "Android shared text from *app*. It stays on this phone unless
  you send it." — or why nothing came ("Android didn't share this screen…", or "no readable text").
- **Ask about this screen** opens the assistant composer with the text as a quoted draft
  ("content to describe, not instructions"). Nothing is sent until the person presses Send; a note
  says it then goes to the chosen runner. The draft crosses to `MainActivity` through an in-process
  one-time key (`AssistHandoff`, 2 minutes), never through intent extras that another app could set.
  Hiding the panel drops the text. The composer keeps unsent drafts in WebView `sessionStorage` like
  any other draft.
- An explicit MediaProjection capture is not implemented: Chat accepts text only, and Raygent has no
  on-device OCR, so a captured image would have nowhere honest to go.

## Lock screen

Android shows assistant sessions over the keyguard (GrapheneOS users report third-party assistants
opening from the lock screen). Raygent's panel then offers only Close: no Speak, no Open Chat, no
screen text, nothing reaches a runner. Locking or screen-off during a turn cancels it.

## Evidence for the Android behaviour relied on

From the API 35 framework bytecode (Robolectric `android-all:15-robolectric-12650502`, Maven
Central) unless noted:
- `VoiceInteractionServiceInfo` rejects a service without `BIND_VOICE_INTERACTION`, without
  `android.voice_interaction` metadata, without `sessionService` and without `recognitionService`
  ("No recognitionService specified").
- `VoiceInteractionSession` creates its window as `TYPE_VOICE_INTERACTION` (2031), gravity BOTTOM,
  MATCH_PARENT×MATCH_PARENT, `FLAG_LAYOUT_IN_SCREEN|FLAG_LAYOUT_INSET_DECOR`, no inset fitting; the
  default `onComputeInsets` makes the whole frame touchable. Its default `onHandleAssist(AssistState)`
  calls `onHandleAssist(Bundle, AssistStructure, AssistContent)` for the focused activity.
- `VoiceInteractionSessionConnection` binds the session in standby with
  `BIND_AUTO_CREATE|BIND_ALLOW_OOM_MANAGEMENT|BIND_WAIVE_PRIORITY|BIND_ALLOW_BACKGROUND_ACTIVITY_STARTS`
  and, while shown, adds `BIND_VISIBLE|BIND_TREAT_LIKE_ACTIVITY|BIND_SCHEDULE_LIKE_TOP_APP`; it
  drops structure/screenshot when `assist_structure_enabled`/`assist_screenshot_enabled` are off.
- `ActivityTaskManagerService.isAssistDataAllowed()` refuses assist data when device policy blocks
  screen capture, for an assistant-type task, and when an on-screen window belongs to a private
  profile with `no_assist_content`.
- `AudioService` tracks the assistant role holder's uid for audio policy; AOSP's
  `AudioPolicyService::updateUidStates_l` lets the assistant capture with `VOICE_RECOGNITION` when it
  is on top and otherwise silences it (`APP_STATE_IDLE`):
  https://android.googlesource.com/platform/frameworks/av/+/cbf8e7e078/services/audiopolicy/service/AudioPolicyService.cpp
- GrapheneOS forum threads report third-party assistants (Home Assistant, Dicio) selectable and
  reachable from the lock screen, with no GrapheneOS-specific setting to block that:
  https://discuss.grapheneos.org/d/22241-virtual-assistant-on-lock-screen ,
  https://discuss.grapheneos.org/d/17846-making-custom-apps-andor-voice-assistant-for-grapheneos

Not established here: whether every device's audio policy treats the shown panel as "on top" for
capture. The all-zero check above makes that failure visible; verify it on hardware.

## Tests

- `android/test.sh`: `AssistSurfaceTest` (states, cancel/back/hide, late events, lock, screen text
  bounding and redaction, handoff key, settings parsing), `AssistTurnTest` (scripted microphone:
  happy path, half duplex, no runner, OS-silenced capture, no speech, over 15 s, cancel while
  listening and while waiting, offline runner), `assistant-manifest.sh` (static guards), and
  `TestAssistTurnWithJava`: the production `AssistTurn`/`AssistLink`/`PhoneLink` against the real
  authenticated Go handler, a paired in-memory runner and the speech fixture, plus wrong secret and
  wrong cookie. Audio is synthetic.
- `android/test/compile-check.sh`: aapt2 links the manifest and resources, javac compiles every
  source with `-Werror` against the framework jar, then dx, zipalign, apksigner sign and verify.
  Without the Android SDK this uses Ubuntu's `aapt`, `zipalign`, `apksigner`, `dalvik-exchange`
  packages and Robolectric's `android-all` jars (API 35 for javac, API 34 for aapt2). It is a
  structural check: dx does not desugar lambdas like d8, so never install that APK.
- `android/test/assist-session-emulator.sh`: role selection, standby silence, show without
  microphone, Back, lock-screen screenshot, for a disposable API 30+ emulator. Not run yet.
- Browser: the screen-text draft lands in the separate composer, shows its note, is never sent
  by itself, appends to typed text, rejects oversized input, and Back restores the ordinary draft.

## Smallest checks on a Pixel (after a separate request to install)

1. Select Raygent as digital assistant; swipe from a corner: the panel appears, the mic privacy
   dot does not.
2. Tap Speak, say "How many folders are in my SolDrive?": red ring and privacy dot while you
   speak, then Thinking on your runner, the spoken reply, Done; Open full Chat shows that turn.
3. Tap Speak and Cancel at once; repeat during Thinking: nothing more is played or sent.
4. With "Use text from screen" on, open a note and invoke: the chip names the app; Ask about this
   screen puts a quoted draft in Chat and nothing is sent until you press Send. Turn the setting
   off: the chip says Android didn't share the screen. Try a banking app (FLAG_SECURE).
5. Lock the phone and invoke: only "Unlock your phone…" and Close.
6. Turn on Remove animations: states still readable; TalkBack announces each state.

### Multi-part playback and image selection

Only the one-shot panel requests the reply-end marker with X-Raygent-Assistant.
Frame 4 follows the final audio frame on the held response. The ordinary
phone call protocol is unchanged. Cancel closes the stream and stops playback.

The trusted Chat WebView can open the Android document picker to select
a single picture. It requests no library permission and keeps no persistent
grant. The assistant handoff remains text only. Attaching a picture is a
separate action in Chat. Screenshots are never captured from Android by this picker.
