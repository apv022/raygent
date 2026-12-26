// The speaking voice, installed on the runner.
import { picker } from '/drive.js';
import { $, state } from '/state.js';
import { voiceFetch } from '/voice.js';

export function speechSetup(picker, note, controls) {
  const st = state.settings;
  const device = st.host || 'local';
  const runner = st.devices?.find(d => d.id === st.host)?.name || st.host_name || 'this computer';
  const chooser = $('settings-body').querySelector('[data-host]');
  const original = chooser?.value;
  const current = () => picker.isConnected && !$('settings').hidden &&
    (state.settings?.host || 'local') === device && chooser?.value === original;
  const action = (label, fn) => {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'mini';
    button.textContent = label;
    button.onclick = () => { if (current()) fn(); };
    controls.append(button);
  };
  function retry(message) {
    note.textContent = message;
    controls.replaceChildren();
    action('Check again', check);
  }
  function confirmInstall() {
    controls.replaceChildren();
    note.textContent = `Download optional Kokoro English on ${runner}? About 333 MiB from GitHub, verified before installation. Allow 800 MiB free (382 MiB installed). Piper stays available.`;
    action('Cancel', check);
    action(`Download and install on ${runner}`, () => request('install'));
  }
  async function request(op) {
    if (!current()) return;
    controls.replaceChildren();
    if (op === 'install') note.textContent = `Starting installation on ${runner}…`;
    try {
      const r = await fetch('/api/runner-kokoro', {method:'POST', redirect:'error',
        headers:{'Content-Type':'application/json','X-Raygent-Settings':'model'},
        body:JSON.stringify({device,op})});
      if (!r.ok) throw new Error();
      const s = await r.json();
      if (!current()) return;
      if (s.device !== device) throw new Error();
      switch (s.phase) {
        case 'running':
          note.textContent = `${runner} · ${s.message}`;
          setTimeout(() => request('status'), 1250);
          break;
        case 'installed':
          return check(true);
        case 'available':
        case 'failed':
          note.textContent = s.message || 'Optional English voice · 333 MiB download · 800 MiB free space needed.';
          action(`${s.phase === 'failed' ? 'Retry' : 'Install'} Kokoro on ${runner}`, confirmInstall);
          break;
        default:
          retry(s.message || 'This runner cannot install Kokoro.');
      }
    } catch { retry('Could not confirm installation. Check runner connectivity and update Raygent on both devices.'); }
  }
  async function check(verify = false) {
    controls.replaceChildren();
    note.textContent = `Checking speech on ${runner}…`;
    try {
      const response = await voiceFetch('status');
      const s = await response.json();
      if (!current()) return;
      picker.options[1].disabled = !s.ready || !s.kokoro;
      if (!s.ready) return retry(s.error || 'Speech unavailable on this runner.');
      if (s.kokoro) {
        note.textContent = `Kokoro installed on ${runner}. Select Kokoro above to use it, or choose Piper to switch back.`;
        return;
      }
      if (verify) return retry('The selected runner has not confirmed speech availability.');
      if (!s.kokoro_install) return retry('This runner requires a Linux x64 Raygent release with the Kokoro helper.');
      await request('status');
    } catch { retry('Cannot reach speech on the selected runner.'); }
  }
  check();
}
