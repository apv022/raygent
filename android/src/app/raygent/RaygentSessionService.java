package app.raygent;

import android.os.Bundle;
import android.service.voice.VoiceInteractionSession;
import android.service.voice.VoiceInteractionSessionService;

/** Creates the bottom-of-screen assistant panel when the person invokes Raygent. */
public final class RaygentSessionService extends VoiceInteractionSessionService {
    @Override public VoiceInteractionSession onNewSession(Bundle args) {
        return new RaygentSession(this);
    }
}
