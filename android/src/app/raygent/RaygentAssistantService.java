package app.raygent;

import android.service.voice.VoiceInteractionService;

/**
 * Raygent as Android's digital assistant (Settings → Apps → Default apps → Digital assistant app).
 *
 * The system keeps this service bound whenever Raygent is the selected assistant, so it must stay
 * idle: no hotword, no microphone, no network, no Backend. Everything happens in RaygentSession,
 * which the system creates only when the person invokes the assistant (gesture, button, etc.).
 * See android/ASSISTANT.md.
 */
public final class RaygentAssistantService extends VoiceInteractionService {
    // Intentionally empty: standby means nothing runs.
}
