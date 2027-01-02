// Presets share a model. The runner supplies only installed packs. The
// browser never sees a filesystem path and never installs speech software.
import { ReadAloud } from '/read-aloud.js';
import { reader } from '/readaloud.js';
import { $, state } from '/state.js';
import { dictating, phoneCall, speechStatus, voice, voiceFetch } from '/voice.js';

const languages = {
  en: ['English', "Wait, really? Well, I thought you'd call on Friday, not today. I'm glad you did."],
  ar: ['Arabic', 'مرحباً، هذا مثال على صوتي.'],
  de: ['German', 'Hallo, so klingt meine Stimme.'],
  es: ['Spanish', 'Hola, así suena mi voz.'],
  fi: ['Finnish', 'Hei, tältä ääneni kuulostaa.'],
  fr: ['French', 'Bonjour, voici un exemple de ma voix.'],
  hi: ['Hindi', 'नमस्ते, यह मेरी आवाज़ का एक उदाहरण है।'],
  it: ['Italian', 'Ciao, questa è la mia voce.'],
  ja: ['Japanese', 'こんにちは。これは私の声のサンプルです。'],
  ko: ['Korean', '안녕하세요. 제 목소리를 들어 보세요.'],
  nl: ['Dutch', 'Hallo, zo klinkt mijn stem.'],
  no: ['Norwegian', 'Hei, slik høres stemmen min ut.'],
  pl: ['Polish', 'Cześć, tak brzmi mój głos.'],
  pt: ['Portuguese', 'Olá, esta é a minha voz.'],
  sv: ['Swedish', 'Hej, så här låter min röst.'],
};
const locales = { 'en-gb': 'British English', 'en-us': 'American English', characters: 'English characters' };
let preview;
export function stopSpeechPreview() {
  preview?.stop();
  preview = null;
}

export function speechSetup(form) {
  stopSpeechPreview();
  const find = key => form.querySelector(`[data-${key}]`);
  const model = find('speech-model'), picker = find('speech'), note = find('speech-note');
  const play = find('speech-preview'), save = find('speech-save'), retry = find('speech-retry');
  const device = state.settings.host || 'local';
  const chooser = $('settings-body').querySelector('[data-host]');
  const original = chooser?.value;
  const current = () => form.isConnected && !$('settings').hidden &&
    (state.settings?.host || 'local') === device && chooser?.value === original;
  let status;
  const pack = () => status.packs.find(p => p.id === model.value);
  const choice = () => ({model: model.value, voice: picker.value});
  const controls = busy => {
    model.disabled = busy || status.packs.length === 1;
    picker.disabled = play.disabled = busy;
    save.disabled = busy || (status.selection.model === model.value && status.selection.voice === picker.value);
  };
  function changed() {
    stopSpeechPreview();
    const p = pack();
    const v = p.voices.find(v => v.id === picker.value);
    const license = p.license === 'apache-2.0' ? 'Bundled · Apache 2.0' : 'Local pack · CC BY-NC 4.0 · Non-commercial use only';
    note.textContent = `${locales[v.locale] || v.locale} · ${license}`;
    controls(false);
  }
  function presets() {
    picker.replaceChildren();
    const groups = new Map();
    const p = pack();
    for (const v of p.voices) {
      if (!groups.has(v.locale)) {
        const group = document.createElement('optgroup');
        group.label = locales[v.locale] || v.locale;
        groups.set(v.locale, group);
        picker.append(group);
      }
      const label = v.id === 'dME3IWyZBvmh1n1q' && p.id === '31m-en' ? v.name + ' · Default' : v.name;
      groups.get(v.locale).append(new Option(label, v.id));
    }
    if (model.value === status.selection.model) picker.value = status.selection.voice;
    changed();
  }
  async function check() {
    stopSpeechPreview();
    model.disabled = picker.disabled = save.disabled = play.disabled = true;
    model.replaceChildren();
    picker.replaceChildren();
    retry.hidden = true;
    note.textContent = 'Checking the selected runner…';
    try {
      const s = await speechStatus();
      if (!current()) return;
      status = s;
      for (const p of s.packs) {
        const language = languages[p.language]?.[0] || p.language;
        model.append(new Option(`Phonon ${p.id.split('-')[0].toUpperCase()} · ${language}`, p.id));
      }
      model.value = s.selection.model;
      presets();
    } catch (err) {
      if (!current()) return;
      note.textContent = err.message || 'Speech unavailable on this runner.';
      retry.hidden = false;
    }
  }
  model.onchange = presets;
  picker.onchange = changed;
  retry.onclick = check;
  play.onclick = async () => {
    if (!current()) return;
    if (preview?.playing) { stopSpeechPreview(); return; }
    if (voice.on || phoneCall || dictating.active) {
      note.textContent = 'End the call or dictation to preview a voice.';
      return;
    }
    reader.stop();
    const selected = choice();
    const sample = new ReadAloud((text, signal) => voiceFetch('speak', {
      method: 'POST', signal, body: JSON.stringify({...selected, text}),
      headers: {'Content-Type':'application/json', 'X-Raygent-Voice-Binding':status.binding},
    }));
    preview = sample;
    sample.onchange = () => { play.textContent = sample.playing ? 'Stop preview' : 'Preview'; };
    try { await sample.play(selected.voice, languages[pack().language][1]); }
    catch (err) { if (current() && sample === preview) note.textContent = err.message; }
    finally { if (sample === preview) preview = null; }
  };
  form.onsubmit = async event => {
    event.preventDefault();
    if (save.disabled || !current()) return;
    stopSpeechPreview();
    const selected = choice();
    controls(true);
    note.textContent = 'Checking the model and voice…';
    try {
      const response = await voiceFetch('select', {
        method: 'POST', redirect: 'error', body: JSON.stringify(selected),
        headers: {'Content-Type':'application/json','X-Raygent-Settings':'model','X-Raygent-Voice-Binding': status.binding},
      });
      const result = await response.json();
      if (!current()) return;
      if (result.binding !== status.binding || result.selection?.voice !== selected.voice ||
          result.selection?.model !== selected.model) throw new Error('Could not confirm the new voice.');
      status.selection = selected;
      reader.stop();
      note.textContent = 'Saved for calls and reading aloud on this device. Active calls keep their current voice.';
    } catch (err) {
      if (current()) { note.textContent = err.message; retry.hidden = false; }
    } finally { if (current()) controls(false); }
  };
  check();
}
