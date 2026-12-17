// Private stdin/stdout worker for the pinned Linux x86-64 speech pack.
#include <sherpa-onnx/c-api/c-api.h>
#include <stdio.h>
#include <stdint.h>
#include <string.h>

int main(void) {
    SherpaOnnxOfflineTtsConfig c = {0};
    c.model.kokoro.model = "model.onnx";
    c.model.kokoro.tokens = "tokens.txt";
    c.model.kokoro.voices = "voices.bin";
    c.model.kokoro.data_dir = "espeak-ng-data";
    c.model.kokoro.length_scale = 1.f;
    c.model.num_threads = 2;
    c.model.provider = "cpu";
    c.max_num_sentences = 1;
    c.silence_scale = 1.f;
    const SherpaOnnxOfflineTts *tts = SherpaOnnxCreateOfflineTts(&c);
    if (!tts) return 1;
    char line[1802];
    while (fgets(line, sizeof line, stdin)) {
        char *end = strchr(line, '\n');
        if (!end) return 2;
        *end = 0;
        const SherpaOnnxGeneratedAudio *a = SherpaOnnxOfflineTtsGenerate(tts, line, 0, 1.f);
        if (!a || a->sample_rate != 24000 || a->n <= 0 || a->n > 8000000) return 3;
        uint32_t count = a->n;
        fwrite(&count, sizeof count, 1, stdout);
        for (int i = 0; i < a->n; i++) {
            float x = a->samples[i];
            int16_t pcm = x < -1 ? -32767 : x > 1 ? 32767 : x * 32767;
            fwrite(&pcm, sizeof pcm, 1, stdout);
        }
        SherpaOnnxDestroyOfflineTtsGeneratedAudio(a);
        if (fflush(stdout) || ferror(stdout)) return 4;
    }
    SherpaOnnxDestroyOfflineTts(tts);
    return 0;
}
