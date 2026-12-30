// Read one decoded frame. Re-encoding leaves file metadata behind.
function preview(source, width, height) {
  if (!width || !height) throw new Error('No picture was available.');
  const scale = Math.min(1, 1600 / Math.max(width, height));
  const canvas = document.createElement('canvas');
  canvas.width = Math.max(1, Math.round(width * scale));
  canvas.height = Math.max(1, Math.round(height * scale));
  const ctx = canvas.getContext('2d');
  ctx.fillStyle = 'white';
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  ctx.drawImage(source, 0, 0, canvas.width, canvas.height);
  const image = canvas.toDataURL('image/jpeg', 0.9);
  if (!image.startsWith('data:image/jpeg;base64,')) throw new Error('Picture conversion failed.');
  if (image.length > 2796200) throw new Error('Picture too large. Crop it and try again.');
  return image;
}

export async function localPicture(file) {
  if (!['image/png','image/jpeg','image/webp'].includes(file.type) || file.size > 12 * 1024 * 1024)
    throw new Error('Choose a PNG, JPEG or WebP up to 12 MB.');
  const bitmap = await createImageBitmap(file);
  try { return preview(bitmap, bitmap.width, bitmap.height); }
  finally { bitmap.close(); }
}

export async function windowPicture() {
  if (!navigator.mediaDevices?.getDisplayMedia) throw new Error('Window sharing unavailable. Attach a saved screenshot instead.');
  const stream = await navigator.mediaDevices.getDisplayMedia({ audio: false, video: { displaySurface: 'window' }, monitorTypeSurfaces: 'exclude' });
  const video = document.createElement('video');
  const stop = () => stream.getTracks().forEach(t => t.stop());
  let timer;
  addEventListener('pagehide', stop);
  document.addEventListener('visibilitychange', stop);
  try {
    const track = stream.getVideoTracks()[0];
    if (document.hidden || track?.getSettings().displaySurface !== 'window') throw new Error('Select one window. Screens and tabs are excluded.');
    video.muted = true;
    video.srcObject = stream;
    await Promise.race([video.play(), new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error('No window frame received.')), 4000);
    })]);
    if (document.hidden || track.readyState !== 'live') throw new Error('Window sharing stopped.');
    return preview(video, video.videoWidth, video.videoHeight);
  } finally {
    clearTimeout(timer);
    stop();
    video.srcObject = null;
    removeEventListener('pagehide', stop);
    document.removeEventListener('visibilitychange', stop);
  }
}

export async function postPicture(body) {
  const r = await fetch('/api/picture', { method: 'POST', cache: 'no-store', redirect: 'error',
    headers: { 'Content-Type': 'application/json', 'X-Raygent-Settings': 'access' }, body: JSON.stringify(body) });
  if (r.ok) return r.json();
  const error = new Error((await r.text()).slice(0, 300) || 'Picture unavailable on this runner.');
  error.unsent = r.status >= 400 && r.status < 500;
  throw error;
}
