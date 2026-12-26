// One WebRTC conversation. The only upstream application messages are
// fixed lifecycle receipts. Neither captions nor provider events admit work.
export class LiveCall {
  constructor(render, ended) {
    this.render = render;
    this.ended = ended;
    this.fragments = [];
    this.events = new Set();
    this.delegations = new Set();
    this.controller = new AbortController();
    this.input = this.output = '';
    this.seconds = 0;
  }

  async start(device) {
    this.timeout = setTimeout(() => this.stop('Live setup timed out.'), 30000);
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: {echoCancellation: true, noiseSuppression: true}, video: false,
      });
      if (this.stopped) { stream.getTracks().forEach(t => t.stop()); return; }
      this.stream = stream;
      const [track] = stream.getAudioTracks();
      track.onended = () => this.stop('Microphone disconnected.');
      const pc = this.pc = new RTCPeerConnection();
      this.audio = new Audio();
      this.audio.autoplay = true;
      pc.ontrack = e => {
        if (this.stopped) return;
        this.audio.srcObject = e.streams[0] || new MediaStream([e.track]);
        this.audio.play().catch(() => this.stop('Playback blocked. Allow audio before calling.'));
      };
      pc.onconnectionstatechange = () => {
        if (['failed','closed','disconnected'].includes(pc.connectionState)) this.stop('Live disconnected.');
      };
      pc.addTrack(track, stream);
      const channel = this.channel = pc.createDataChannel('oai-events');
      channel.onmessage = e => {
        try { this.receive(JSON.parse(e.data)); }
        catch { this.stop('Invalid Live event.'); }
      };
      channel.onerror = channel.onclose = () => this.finish('Live connection closed. Usage unconfirmed.');
      await pc.setLocalDescription(await pc.createOffer());
      if (this.stopped) return;
      if (pc.iceGatheringState !== 'complete') await new Promise(resolve => {
        pc.onicegatheringstatechange = () => { if (pc.iceGatheringState === 'complete') resolve(); };
        this.controller.signal.addEventListener('abort', resolve, {once:true});
      });
      if (this.stopped) return;
      this.startedAt = Date.now();
      this.lastActivity = this.startedClock = performance.now();
      this.tick = setInterval(() => this.updateTime(), 500);
      const response = await fetch('/api/voice/live', {
        method:'POST', redirect:'error', cache:'no-store', signal:this.controller.signal,
        headers:{'Content-Type':'application/json','X-Raygent-Settings':'access'},
        body:JSON.stringify({sdp:pc.localDescription.sdp, paid:true, device}),
      });
      if (!response.ok) {
        const reason = [400,403,409,429,502].includes(response.status) ? (await response.text()).slice(0,160) : 'Live unavailable.';
        this.stop(reason);
        return;
      }
      const {sdp} = await response.json();
      if (!this.stopped) await pc.setRemoteDescription({type:'answer',sdp});
    } catch {
      this.stop(this.stream ? 'Live connection failed. Check Settings or choose local voice.' : 'Allow microphone access before calling.');
    }
  }

  // Caption gaps alone are ambiguous. Sample local and incoming WebRTC
  // levels as well, and keep the independent absolute deadline.
  async sampleLevels() {
    if (this.sampling || !this.pc?.getStats) return;
    this.sampling = true;
    try {
      const stats = await this.pc.getStats();
      stats.forEach(s => {
        if (s.kind === 'audio' && (s.type === 'media-source' || s.type === 'inbound-rtp') &&
            s.audioLevel > 0.015) this.lastActivity = performance.now();
      });
    } catch { /* No device statistics. The foreground deadline still applies. */ }
    finally { this.sampling = false; }
  }

  updateTime() {
    if (this.stopped) return;
    this.seconds = Math.floor(Math.max(Date.now() - this.startedAt, performance.now() - this.startedClock) / 1000);
    this.sampleLevels();
    if (this.seconds >= 300) {
      this.stop('Five-minute Live limit reached.');
    } else if (performance.now() - this.lastActivity >= 90000) {
      this.stop('Live ended after 90 seconds without activity.');
    }
    this.render();
  }

  receive(e) {
    if (e.type === 'session.closed') {
      this.finish(Number.isFinite(e.usage?.seconds) ? 'Live usage ' + e.usage.seconds + ' seconds.' : 'Live closed.');
      return;
    }
    if (this.stopped) return;
    if (e.type === 'error' || e.type === 'session.error') return this.stop('Live reported an error.');
    if (this.muting && e.client_event_id === this.muting.id &&
        e.type === (this.muting.value ? 'session.input_audio.muted' : 'session.input_audio.unmuted')) {
      clearTimeout(this.muteTimer);
      if (!this.muting.value) this.stream.getAudioTracks().forEach(t => t.enabled = true);
      this.muting = null;
      this.render();
      return;
    }
    if (e.type === 'session.started') {
      clearTimeout(this.timeout);
      this.ready = true;
      this.render();
      return;
    }
    if (!this.ready || !e.event_id || this.events.has(e.event_id)) return;
    this.events.add(e.event_id);
    if (e.type === 'session.delegation.created') {
      const d = e.delegation;
      if (d?.target !== 'client' || typeof d.id !== 'string' || !d.id || this.delegations.has(d.id)) return;
      this.delegations.add(d.id);
      this.lastActivity = performance.now();
      if (this.job) {
        this.request = d.id;
        this.send('session.thinking.append',{delegation_id:d.id,content:'This Chat already has a linked task. Nothing changed. Cancellation requires the owner to press Cancel Coder task. Wait for verified status.'});
        this.render();
        return;
      }
      this.request = d.id;
      this.lastStatus = '';
    } else if (['session.input_transcript.delta','session.output_transcript.delta'].includes(e.type)) {
      if (typeof e.delta !== 'string') return;
      const speaker = e.type.includes('.input_') ? 'input' : 'output';
      this.fragments.push({speaker, text:e.delta, start:e.start_ms, end:e.end_ms});
      this.lastActivity = performance.now();
      this[speaker] += e.delta;
      if (speaker === 'input') this.heardAt = Date.now();
    } else return;
    this.render();
  }

  send(type, fields = {}) {
    if (!this.ready || this.channel.readyState !== 'open') return;
    try { this.channel.send(JSON.stringify({type,event_id:crypto.randomUUID(),...fields})); }
    catch { this.finish('Live send failed. Usage unconfirmed.'); }
  }

  status(status) {
    if (!this.ready || this.stopped || status === this.lastStatus) return;
    const text = {
      running:'The linked Coder task is running.',
      confirming:'Coder needs approval in Raygent.',
      completed:'Coder finished. Open Coder to verify its changes and tests.',
      interrupted:'Coder was interrupted.', failed:'Coder failed.', cancelled:'Coder was cancelled.',
      review:'No new work started. The owner must review the request on screen.',
    }[status];
    if (typeof text !== 'string') return;
    this.lastActivity = performance.now();
    this.lastStatus = status;
    this.send(status === 'running' || status === 'review' ? 'session.thinking.append' : 'session.commentary.append',
      {delegation_id:this.request || null,content:text});
  }

  mute(value) {
    if (this.stopped || !this.ready || this.muting) return;
    // Stop local capture immediately. Re-enable only after the matching acknowledgment.
    if (value) this.stream.getAudioTracks().forEach(t => t.enabled = false);
    this.lastActivity = performance.now();
    this.muting = {id:crypto.randomUUID(),value};
    this.muteTimer = setTimeout(() => this.stop('Live mute change unconfirmed.'),5000);
    this.send(value ? 'session.input_audio.mute' : 'session.input_audio.unmute',{event_id:this.muting.id});
  }

  release() {
    this.stopped = true;
    clearTimeout(this.timeout);
    clearInterval(this.tick);
    clearTimeout(this.muteTimer);
    this.controller.abort();
    this.stream?.getTracks().forEach(t => t.stop());
    if (this.audio) { this.audio.pause(); this.audio.srcObject = null; }
  }

  stop(reason = '') {
    if (this.stopped) return;
    this.release();
    this.reason = reason;
    this.render();
    if (this.ready && this.channel.readyState === 'open') {
      this.drain = setTimeout(() => this.finish('Live usage unconfirmed.'), 15000);
      this.send('session.close');
    } else this.finish(this.startedAt ? 'Live usage unconfirmed.' : '');
  }

  finish(message) {
    if (this.finished) return;
    this.finished = true;
    clearTimeout(this.drain);
    if (!this.stopped) this.release();
    this.channel?.close();
    this.pc?.close();
    this.ended([this.reason,message].filter(Boolean).join(' '));
  }
}
