package app.raygent;

import android.content.Intent;
import android.os.RemoteException;
import android.speech.RecognitionService;
import android.speech.SpeechRecognizer;

/**
 * Android lists an app as a selectable digital assistant only if its voice-interaction metadata
 * names a RecognitionService (VoiceInteractionServiceInfo: "No recognitionService specified").
 * Raygent does not offer speech recognition to other apps: this service never opens the
 * microphone and answers every request with an error. It is marked not selectable as the
 * system's default recognizer (res/xml/raygent_recognizer.xml).
 */
public final class RaygentRecognitionService extends RecognitionService {
    @Override protected void onStartListening(Intent intent, Callback listener) {
        try { listener.error(SpeechRecognizer.ERROR_CLIENT); } catch (RemoteException ignored) { /* caller gone */ }
    }

    @Override protected void onStopListening(Callback listener) { }

    @Override protected void onCancel(Callback listener) { }
}
