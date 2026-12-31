// 客户页一键打电话：右下角的小电话窗口。
// 声音：浏览器麦克风 ⇄ tracker ⇄ HiDeck（4G 模块打出去）。格式是 8kHz μ-law，每 20ms 一帧 160 字节。
// 页面上任何带 data-call="+1…" 的按钮点了都会拨这个号码（data-call-label 是打给谁，data-contact 是联系人 id）。
(function () {
    'use strict';

    // ---------- 声音编解码（主线程和 AudioWorklet 共用同一段代码） ----------
    var CORE = [
        'class PhoneCore {',
        '  constructor(rate) { this.rate = rate; this.muted = false; this.acc = 0; this.n = 0; this.phase = 0;',
        '    this.frame = new Uint8Array(160); this.fill = 0; this.q = new Float32Array(16000); this.head = 0; this.size = 0;',
        '    this.pos = 0; this.primed = false; }',
        '  static ulawToFloat(u) { u = ~u & 0xff; var sign = u & 0x80, exp = (u >> 4) & 7, man = u & 0x0f;',
        '    var s = (((man << 3) + 0x84) << exp) - 0x84; return (sign ? -s : s) / 32768; }',
        '  static floatToUlaw(v) { var s = Math.max(-1, Math.min(1, v)) * 32767 | 0; var sign = (s >> 8) & 0x80;',
        '    if (sign) s = -s; if (s > 32635) s = 32635; s += 0x84; var exp = 7;',
        '    for (var m = 0x4000; (s & m) === 0 && exp > 0; exp--, m >>= 1) {}',
        '    return (~(sign | (exp << 4) | ((s >> (exp + 3)) & 0x0f))) & 0xff; }',
        // 收到对方的声音：放进队列；积压超过 0.3 秒就丢掉旧的，免得越拖越慢。
        '  push(bytes) { if (this.size > 2400) { var drop = this.size - 800; this.head = (this.head + drop) % this.q.length; this.size -= drop; }',
        '    for (var i = 0; i < bytes.length && this.size < this.q.length; i++) { this.q[(this.head + this.size) % this.q.length] = PhoneCore.ulawToFloat(bytes[i]); this.size++; } }',
        // 播放：8kHz 线性插值到声卡采样率；先攒 60ms 再开始，防止断断续续。
        '  render(out) { var step = 8000 / this.rate; if (!this.primed && this.size >= 480) this.primed = true;',
        '    for (var i = 0; i < out.length; i++) { if (!this.primed || this.size < 2) { out[i] = 0; this.primed = false; continue; }',
        '      var w = Math.floor(this.pos), f = this.pos - w, a = this.q[(this.head + w) % this.q.length], b = this.q[(this.head + w + 1) % this.q.length];',
        '      out[i] = a + (b - a) * f; this.pos += step; var used = Math.floor(this.pos);',
        '      if (used > 0) { var adv = Math.min(used, this.size); this.head = (this.head + adv) % this.q.length; this.size -= adv; this.pos -= used; } } }',
        // 麦克风：按 8kHz 取平均降采样，凑满 160 个样本发一帧。
        '  capture(input, send) { for (var i = 0; i < input.length; i++) { this.acc += input[i]; this.n++; this.phase += 8000;',
        '      if (this.phase >= this.rate) { this.phase -= this.rate; var v = this.muted ? 0 : this.acc / this.n; this.acc = 0; this.n = 0;',
        '        this.frame[this.fill++] = PhoneCore.floatToUlaw(v);',
        '        if (this.fill === 160) { send(this.frame.buffer.slice(0)); this.fill = 0; } } } }',
        '}'
    ].join('\n');
    var WORKLET = CORE + '\n' + [
        'class TrackerPhoneAudio extends AudioWorkletProcessor {',
        '  constructor(o) { super(); this.core = new PhoneCore(sampleRate); this.mic = !!(o.processorOptions && o.processorOptions.mic);',
        '    this.port.onmessage = (e) => { if (e.data instanceof ArrayBuffer) this.core.push(new Uint8Array(e.data)); else if (e.data && typeof e.data.muted === "boolean") this.core.muted = e.data.muted; }; }',
        '  process(inputs, outputs) { var out = outputs[0] && outputs[0][0]; if (out) { this.core.render(out); for (var c = 1; c < outputs[0].length; c++) outputs[0][c].set(out); }',
        '    var inp = inputs[0] && inputs[0][0]; if (this.mic && inp && inp.length) this.core.capture(inp, (b) => this.port.postMessage(b, [b])); return true; }',
        '}',
        'registerProcessor("tracker-phone-audio", TrackerPhoneAudio);'
    ].join('\n');

    // 一条声音通道：AudioWorklet 优先；非 https 页面没有 AudioWorklet，就用 ScriptProcessor（只能听）。
    function Audio2(onDrop) {
        this.onDrop = onDrop;
        this.ctx = null; this.node = null; this.src = null; this.ws = null; this.core = null; this.closed = false;
    }
    Audio2.prototype.open = async function (url, mic) {
        var AC = window.AudioContext || window.webkitAudioContext;
        if (!AC) throw new Error('这个浏览器不支持网页声音，换 Chrome 或 Edge 试试');
        var ctx = this.ctx = new AC({ latencyHint: 'interactive' });
        var self = this, send = function (buf) { if (self.ws && self.ws.readyState === 1) self.ws.send(buf); };
        if (ctx.audioWorklet) {
            var blob = URL.createObjectURL(new Blob([WORKLET], { type: 'application/javascript' }));
            try { await ctx.audioWorklet.addModule(blob); } finally { URL.revokeObjectURL(blob); }
            var node = this.node = new AudioWorkletNode(ctx, 'tracker-phone-audio', { numberOfInputs: 1, numberOfOutputs: 1, outputChannelCount: [1], processorOptions: { mic: !!mic } });
            node.port.onmessage = function (e) { if (e.data instanceof ArrayBuffer) send(e.data); };
            this.deliver = function (buf) { node.port.postMessage(buf, [buf]); };
            this.setMutedImpl = function (m) { node.port.postMessage({ muted: m }); };
        } else {
            var Core = new Function(CORE + '\nreturn PhoneCore;')();
            var core = this.core = new Core(ctx.sampleRate);
            var sp = this.node = ctx.createScriptProcessor(1024, 1, 1);
            sp.onaudioprocess = function (e) {
                if (mic) core.capture(e.inputBuffer.getChannelData(0), send);
                core.render(e.outputBuffer.getChannelData(0));
            };
            this.deliver = function (buf) { core.push(new Uint8Array(buf)); };
            this.setMutedImpl = function (m) { core.muted = m; };
        }
        this.node.connect(ctx.destination);
        if (mic) { this.src = ctx.createMediaStreamSource(mic); this.src.connect(this.node); }
        var ws = this.ws = new WebSocket(url);
        ws.binaryType = 'arraybuffer';
        ws.onmessage = function (e) { if (e.data instanceof ArrayBuffer) self.deliver(e.data); };
        await new Promise(function (resolve, reject) {
            var t = setTimeout(function () { reject(new Error('声音通道连不上（15 秒超时）')); }, 15000);
            ws.onopen = function () { clearTimeout(t); resolve(); };
            ws.onclose = function () { clearTimeout(t); reject(new Error('声音通道连不上')); };
        });
        ws.onclose = function () { if (!self.closed && self.onDrop) self.onDrop(); };
        await ctx.resume().catch(function () {});
    };
    Audio2.prototype.setMuted = function (m) { if (this.setMutedImpl) this.setMutedImpl(m); };
    Audio2.prototype.close = function () {
        this.closed = true;
        if (this.ws) { this.ws.onclose = null; try { this.ws.close(); } catch (e) {} this.ws = null; }
        if (this.src) { this.src.disconnect(); this.src = null; }
        if (this.node) { this.node.disconnect(); this.node = null; }
        if (this.ctx) { this.ctx.close().catch(function () {}); this.ctx = null; }
    };

    // ---------- 和后台说话 ----------
    async function req(method, url, body, lease) {
        var headers = {};
        if (body !== undefined) headers['Content-Type'] = 'application/json';
        if (lease) headers['X-Phone-Lease'] = lease;
        var r = await fetch(url, { method: method, credentials: 'same-origin', headers: headers, body: body === undefined ? undefined : JSON.stringify(body) });
        var text = await r.text(), data = {};
        try { data = text ? JSON.parse(text) : {}; } catch (e) { data = { error: text.slice(0, 200) }; }
        if (!r.ok) { var err = new Error(data.error || data.message || ('请求失败（' + r.status + '）')); err.data = data; err.status = r.status; throw err; }
        return data;
    }

    var STATUS = { calling: '正在拨号…', ringing: '对方响铃中…', waiting: '呼叫等待中…', connected: '通话中',
        completed: '已结束', missed: '没人接', rejected: '对方拒接', busy: '对方忙线', failed: '没打出去' };
    var ACTIVE = { calling: 1, ringing: 1, waiting: 1, connected: 1 };

    function fmt(sec) {
        sec = Math.max(0, Math.floor(sec));
        var h = Math.floor(sec / 3600), m = Math.floor(sec % 3600 / 60), s = sec % 60;
        return (h ? h + ':' + String(m).padStart(2, '0') : String(m).padStart(2, '0')) + ':' + String(s).padStart(2, '0');
    }

    // ---------- 通话面板 ----------
    // 客户页上放在右边（店铺信息旁边），客户列表先收起来；别的页面还是右下角的小窗口。
    var bar = null, el = {};
    var S = { phase: 'idle', target: null, media: null, audio: null, mic: null, call: null, logId: 0, connectedAt: 0, endedSec: 0, muted: false, poll: null, tick: null, misses: 0, aborted: false };
    var ICON = {
        mic: '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="9" y="3" width="6" height="11" rx="3"></rect><path d="M5 11a7 7 0 0 0 14 0"></path><path d="M12 18v3"></path></svg>',
        micOff: '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M15 9.3V6a3 3 0 0 0-5.7-1.3"></path><path d="M9 9v2a3 3 0 0 0 5 2.2"></path><path d="M5 11a7 7 0 0 0 11.5 5.4"></path><path d="M19 11a7 7 0 0 1-.6 2.8"></path><path d="M12 18v3"></path><path d="M3 3l18 18"></path></svg>',
        pad: '<svg width="18" height="18" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="6" cy="5" r="1.6"></circle><circle cx="12" cy="5" r="1.6"></circle><circle cx="18" cy="5" r="1.6"></circle><circle cx="6" cy="11" r="1.6"></circle><circle cx="12" cy="11" r="1.6"></circle><circle cx="18" cy="11" r="1.6"></circle><circle cx="6" cy="17" r="1.6"></circle><circle cx="12" cy="17" r="1.6"></circle><circle cx="18" cy="17" r="1.6"></circle><circle cx="12" cy="22" r="1.4"></circle></svg>',
        hang: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 14.5c5-4.7 13-4.7 18 0l-2.2 2.6-3.6-1.4v-2.6a10 10 0 0 0-6.4 0v2.6l-3.6 1.4z"></path></svg>'
    };
    var split = null, listBtn = null;

    function build() {
        if (bar) return;
        split = document.querySelector('.split');
        bar = document.createElement(split ? 'aside' : 'section');
        bar.className = split ? 'card split-call phone-bar phone-panel' : 'phone-bar';
        bar.setAttribute('aria-label', '通话');
        bar.hidden = true;
        bar.innerHTML =
            '<div class="pb-top">' +
            '<div class="pb-head"><div class="pb-who">' +
            '<div class="pb-state" aria-live="polite"><span class="pb-dot" aria-hidden="true"></span><span class="pb-status"></span><span class="pb-time"></span></div>' +
            '<strong class="pb-name"></strong><span class="pb-num"></span></div>' +
            '<div class="pb-ctrl">' +
            '<button type="button" class="pb-round pb-mute" aria-pressed="false" aria-label="静音" title="静音">' + ICON.mic + '</button>' +
            '<button type="button" class="pb-round pb-pad" aria-pressed="false" aria-label="拨号盘" title="拨号盘">' + ICON.pad + '</button>' +
            '<button type="button" class="pb-round pb-hang" aria-label="挂断" title="挂断">' + ICON.hang + '</button>' +
            '<button type="button" class="btn btn-sm btn-primary pb-redial" hidden>重拨</button>' +
            '<button type="button" class="btn btn-sm btn-primary pb-go" hidden>拨打</button>' +
            '<button type="button" class="icon-btn plain pb-close" aria-label="关闭通话面板" title="关闭">✕</button>' +
            '</div></div>' +
            '<p class="pb-note tiny" hidden></p>' +
            '<div class="pb-pick" hidden><span class="tiny muted">号码</span>' +
            '<div class="cc-num"><button type="button" class="cc-btn pb-cc" aria-haspopup="listbox" aria-expanded="false"></button><span class="pb-local"></span></div>' +
            '<p class="pb-cchint tiny" hidden>不知道这个号码是哪个国家的，选好才能拨打。</p>' +
            '<div class="pb-goalbox"><label class="tiny muted" for="pb-goal">这通电话要聊什么 <span class="muted">（选填）</span></label>' +
            '<textarea id="pb-goal" class="pb-goal" rows="3" maxlength="1000" placeholder="邀请她来 1 月 20-22 日迈阿密的看货会，约个时间，顺便确认收到目录没有"></textarea>' +
            '<p class="tiny muted">AI 会结合这里、这家店的介绍和你设置里的公司介绍来给建议。</p></div></div>' +
            '<div class="pb-keys" hidden>' + '123456789*0#'.split('').map(function (k) { return '<button type="button" class="pb-key" data-key="' + k + '">' + k + '</button>'; }).join('') + '</div>' +
            '</div>' +
            '<div class="pb-assist" hidden>' +
            '<p class="pb-hint tiny muted">双方说的话都会转写，自动识别中英文并互译。</p>' +
            '<p class="pb-goalshow tiny" hidden></p>' +
            '<div class="pb-lines" aria-live="polite"></div>' +
            '<div class="pb-sugg" hidden><div class="pb-sugg-head"><h3>建议你这样回 <small>点一条复制</small></h3>' +
            '<button type="button" class="btn-link pb-more">换一批</button></div>' +
            '<p class="pb-think tiny muted" hidden>AI 正在看对方的话和这家店的资料…</p>' +
            '<p class="pb-aerr tiny" hidden></p>' +
            '<div class="pb-items"></div></div>' +
            '</div>';
        if (split) split.appendChild(bar); else document.body.appendChild(bar);
        ['name', 'num', 'close', 'state', 'status', 'time', 'note', 'keys', 'mute', 'pad', 'hang', 'redial', 'pick', 'cc', 'local', 'cchint', 'go',
            'goalbox', 'goal', 'goalshow', 'assist', 'lines', 'sugg', 'more', 'think', 'aerr', 'items'].forEach(function (k) { el[k] = bar.querySelector('.pb-' + k); });
        el.close.addEventListener('click', function () { if (!busy()) closePanel(); });
        el.more.addEventListener('click', moreSuggestions);
        el.items.addEventListener('click', function (e) {
            var b = e.target.closest('[data-say]');
            if (!b) return;
            copyText(b.dataset.say);
            [].forEach.call(el.items.querySelectorAll('.is-copied'), function (x) { x.classList.remove('is-copied'); });
            b.classList.add('is-copied');
        });
        el.hang.addEventListener('click', hangup);
        el.redial.addEventListener('click', function () { if (S.target) start(S.target); });
        el.go.addEventListener('click', dialPicked);
        el.cc.addEventListener('cc-change', pickChanged);
        el.mute.addEventListener('click', function () {
            S.muted = !S.muted;
            if (S.audio) S.audio.setMuted(S.muted);
            el.mute.setAttribute('aria-pressed', S.muted ? 'true' : 'false');
            el.mute.setAttribute('aria-label', S.muted ? '取消静音' : '静音');
            el.mute.title = S.muted ? '已静音，点一下取消' : '静音';
            el.mute.innerHTML = S.muted ? ICON.micOff : ICON.mic;
        });
        el.pad.addEventListener('click', function () {
            el.keys.hidden = !el.keys.hidden;
            el.pad.setAttribute('aria-pressed', el.keys.hidden ? 'false' : 'true');
        });
        el.keys.addEventListener('click', async function (e) {
            var k = e.target.closest('[data-key]');
            if (!k || !S.call || !S.media) return;
            try { await req('POST', '/api/phone/calls/' + encodeURIComponent(S.call.call_id) + '/dtmf', { digit: k.dataset.key }, S.media.lease); }
            catch (err) { note(err.message, true); }
        });
    }

    // ---------- 拨号前选区号 ----------
    var assistAvail = null;
    async function loadPick() {
        await CC.load();
        if (assistAvail === null) assistAvail = !!(await req('GET', '/api/phone/config')).assist;
    }

    function isIntl(raw) { return /^\s*(\+|00)/.test(raw); }

    // 号码去掉国家区号的部分；pretty 时美国、加拿大号码分段显示
    function localPart(t, pretty) {
        var d = t.raw.replace(/\D/g, '');
        if (isIntl(t.raw)) {
            d = d.replace(/^00/, '');
            if (t.code && d.indexOf(t.code) === 0) d = d.slice(t.code.length);
            else if (pretty) return t.raw;
        } else if (t.code === '1' && d.length === 11 && d[0] === '1') d = d.slice(1);
        else if (pretty && !(t.code === '1' && d.length === 10)) return t.raw;
        return pretty && t.code === '1' && d.length === 10 ? d.slice(0, 3) + ' ' + d.slice(3, 6) + ' ' + d.slice(6) : d;
    }

    function pickChanged() {
        var code = el.cc.dataset.code;
        el.go.disabled = !code;
        el.cchint.hidden = !!code;
    }

    // 点「拨打」后先在窗口里确认区号：默认选按国家推出来的（或上次手动选的），推不出来就必须选。
    async function pick(target) {
        build();
        openPanel();
        if (busy()) { toast('正在打电话，先挂断这一通', true); return; }
        reset();
        S.target = target;
        S.phase = 'pick';
        el.name.textContent = target.label || '电话';
        el.num.textContent = target.raw;
        el.time.textContent = '';
        note('');
        el.go.disabled = true;
        paint('准备拨打', 'wait');
        CC.set(el.cc, '', '');
        el.local.textContent = target.raw;
        el.cchint.hidden = true;
        try { await loadPick(); } catch (e) { note(e.message, true); return; }
        if (S.target !== target || S.phase !== 'pick') return;
        var c = CC.byCode(target.code);
        CC.set(el.cc, c ? c.code : '', c ? c.name : '');
        el.local.textContent = localPart(target, true);
        pickChanged();
        el.goalbox.hidden = !assistAvail;
        el.goal.value = target.purpose || loadGoal(target.accountId);
        (c ? el.go : el.cc).focus();
    }

    function dialPicked() {
        if (S.phase !== 'pick') return;
        var code = el.cc.dataset.code;
        if (!code) { el.cc.focus(); return; }
        // 号码自己带着别的区号时，换国家要连号码里的区号一起换掉
        if (code !== S.target.code && isIntl(S.target.raw)) S.target.raw = '+' + code + localPart(S.target);
        S.target.code = code;
        S.target.purpose = el.goalbox.hidden ? '' : el.goal.value.trim();
        saveGoal(S.target.accountId, S.target.purpose);
        start(S.target);
    }

    // 同一家店上次写的通话目的，重拨或再打时不用重写
    function loadGoal(acc) { try { return (acc && localStorage.getItem('call-goal-' + acc)) || ''; } catch (e) { return ''; } }
    function saveGoal(acc, v) { try { if (acc) { if (v) localStorage.setItem('call-goal-' + acc, v); else localStorage.removeItem('call-goal-' + acc); } } catch (e) {} }

    function busy() { return S.phase === 'preparing' || S.phase === 'dialing' || S.phase === 'active'; }

    function note(msg, bad) {
        el.note.hidden = !msg;
        el.note.textContent = msg || '';
        el.note.classList.toggle('bad', !!bad);
    }

    function paint(status, kind) {
        el.status.textContent = status;
        bar.dataset.kind = kind; // wait / live / done / bad
        var live = S.phase === 'active' || S.phase === 'dialing';
        var talking = S.call && S.call.status === 'connected';
        var picking = S.phase === 'pick';
        el.pick.hidden = !picking;
        el.go.hidden = !picking;
        el.state.hidden = el.num.hidden = picking; // 选国家时号码在下面的框里，不重复写
        bar.classList.toggle('is-pick', picking);
        el.hang.hidden = !busy();
        el.redial.hidden = busy() || picking;
        el.close.disabled = busy();
        el.mute.hidden = !talking || !S.mic;
        el.pad.hidden = !talking;
        if (!talking) el.keys.hidden = true;
        el.hang.setAttribute('aria-label', live ? '挂断' : '取消');
        el.hang.title = live ? '挂断' : '取消';
    }

    function clock() {
        if (S.connectedAt) el.time.textContent = fmt((Date.now() - S.connectedAt) / 1000);
        else if (S.phase === 'ended' && S.endedSec) el.time.textContent = fmt(S.endedSec);
        else el.time.textContent = '';
    }

    function reset() {
        clearInterval(S.poll); clearInterval(S.tick);
        S.poll = S.tick = null;
        S.call = null; S.logId = 0; S.connectedAt = 0; S.endedSec = 0; S.muted = false; S.misses = 0; S.aborted = false;
        el.mute.innerHTML = ICON.mic; el.mute.setAttribute('aria-pressed', 'false'); el.mute.setAttribute('aria-label', '静音'); el.mute.title = '静音';
        el.keys.hidden = true; el.pad.setAttribute('aria-pressed', 'false');
        stopAssist();
        el.assist.hidden = true;
        el.lines.innerHTML = '';
        el.items.innerHTML = '';
        el.sugg.hidden = true;
        el.goalshow.hidden = true;
    }

    // ---------- 放在客户页右边 ----------
    function openPanel() {
        bar.hidden = false;
        if (!split) return;
        split.classList.add('in-call');
        if (!listBtn) {
            var head = document.querySelector('.page-head > .row') || document.querySelector('.page-head');
            if (head) {
                listBtn = document.createElement('button');
                listBtn.type = 'button';
                listBtn.className = 'btn btn-link btn-md pb-listbtn';
                listBtn.addEventListener('click', function () { split.classList.toggle('show-list'); syncListBtn(); });
                head.insertBefore(listBtn, head.firstChild);
            }
        }
        if (listBtn) listBtn.hidden = false;
        syncListBtn();
    }

    function syncListBtn() {
        if (listBtn) listBtn.textContent = split.classList.contains('show-list') ? '收起客户列表' : '显示客户列表';
    }

    function closePanel() {
        bar.hidden = true;
        stopAssist();
        if (split) split.classList.remove('in-call', 'show-list');
        if (listBtn) listBtn.hidden = true;
    }

    // ---------- 通话助手：双方说的话 + 建议回复 ----------
    var A = { es: null, on: false, lines: {}, endShown: false };

    function startAssist() {
        if (A.es || !S.media || !S.assistOn) return;
        el.assist.hidden = false;
        el.lines.innerHTML = '<p class="pb-empty small muted">接通了。对方开口后，每句话说完一两秒，这里会出现原话和翻译。</p>';
        A.lines = {}; A.endShown = false;
        var url = '/api/phone/assist/' + encodeURIComponent(S.media.media_id) + '/events?lease=' + encodeURIComponent(S.media.lease);
        var es = A.es = new EventSource(url, { withCredentials: true });
        es.onmessage = function (e) {
            var ev; try { ev = JSON.parse(e.data); } catch (x) { return; }
            onAssist(ev);
        };
        es.onerror = function () {
            if (es.readyState === 2 && A.es === es) { A.es = null; }
        };
    }

    function stopAssist() {
        if (A.es) { A.es.close(); A.es = null; }
        speaking(false);
    }

    function speaking(on) {
        var s = el.lines && el.lines.querySelector('.pb-speaking');
        if (on && !s) {
            s = document.createElement('p');
            s.className = 'pb-speaking small';
            s.textContent = '对方在说话，说完就出字…';
            el.lines.appendChild(s);
            scrollLines();
        } else if (!on && s) s.remove();
    }

    function scrollLines() {
        var box = el.lines;
        if (box.scrollHeight - box.scrollTop - box.clientHeight < 120) box.scrollTop = box.scrollHeight;
    }

    function mmss(ms) { var s = Math.floor((ms || 0) / 1000); return String(Math.floor(s / 60)).padStart(2, '0') + ':' + String(s % 60).padStart(2, '0'); }

    var LANG_NAMES = { es: '西语', pt: '葡语', fr: '法语', de: '德语', it: '意语', ja: '日语', ko: '韩语', vi: '越南语', ru: '俄语', ar: '阿拉伯语', hi: '印地语', th: '泰语', id: '印尼语', tr: '土耳其语', yue: '粤语' };
    function whoLabel(l) {
        var w = l.who === 'me' ? '我' : '对方';
        if (l.lang && l.lang !== 'zh' && l.lang !== 'en') w += ' · ' + (LANG_NAMES[l.lang] || l.lang);
        return w;
    }
    // 翻译那一行：中英以外的语言给中文和英文两行
    function fillTrans(tr, l, waiting) {
        tr.textContent = '';
        if (!l.trans && !l.trans2) { tr.textContent = waiting ? '翻译中…' : ''; tr.classList.toggle('is-wait', !!waiting); return; }
        tr.classList.remove('is-wait');
        tr.appendChild(document.createTextNode(l.trans || ''));
        if (l.trans2) { var e = document.createElement('div'); e.className = 'pb-trans2'; e.textContent = l.trans2; tr.appendChild(e); }
    }

    function lineEl(l) {
        var d = A.lines[l.id];
        if (!d) {
            var empty = el.lines.querySelector('.pb-empty');
            if (empty) empty.remove();
            d = A.lines[l.id] = document.createElement('div');
            d.className = 'pb-line' + (l.who === 'me' ? ' is-me' : '');
            d.dataset.at = l.at_ms || 0;
            d.innerHTML = '<div class="pb-meta tiny muted"></div><div class="pb-text"></div><div class="pb-trans"></div>';
            // 两边的句子是分开识别的，按说话时间插到对的位置
            var before = Array.prototype.find.call(el.lines.querySelectorAll('.pb-line'), function (x) {
                return Number(x.dataset.at) > Number(d.dataset.at);
            }) || el.lines.querySelector('.pb-speaking');
            el.lines.insertBefore(d, before);
        }
        d.querySelector('.pb-meta').textContent = whoLabel(l) + ' · ' + mmss(l.at_ms);
        d.querySelector('.pb-text').textContent = l.text;
        fillTrans(d.querySelector('.pb-trans'), l, true);
        scrollLines();
    }

    function onAssist(ev) {
        switch (ev.type) {
            case 'speaking': speaking(true); break;
            case 'idle': speaking(false); break;
            case 'line': if (ev.line) lineEl(ev.line); break;
            case 'thinking': el.sugg.hidden = false; el.think.hidden = false; el.items.classList.add('is-old'); break;
            case 'suggest':
                el.sugg.hidden = false; el.think.hidden = true; el.items.classList.remove('is-old');
                el.items.innerHTML = '';
                (ev.replies || []).forEach(function (r) {
                    var b = document.createElement('button');
                    b.type = 'button';
                    b.className = 'pb-reply';
                    b.dataset.say = r.say;
                    b.innerHTML = '<span class="pb-say"></span><span class="pb-mean"></span>';
                    b.querySelector('.pb-say').textContent = r.say;
                    b.querySelector('.pb-mean').textContent = r.mean || '';
                    el.items.appendChild(b);
                });
                break;
            case 'error':
                el.think.hidden = true; el.items.classList.remove('is-old');
                el.sugg.hidden = false;
                el.aerr.hidden = false; el.aerr.textContent = ev.message || '通话助手出错了';
                clearTimeout(A.errT); A.errT = setTimeout(function () { el.aerr.hidden = true; }, 8000);
                break;
            case 'end':
                if (A.es) { A.es.close(); A.es = null; }
                speaking(false);
                break;
        }
    }

    async function moreSuggestions() {
        if (!S.media) return;
        try { await req('POST', '/api/phone/assist/' + encodeURIComponent(S.media.media_id) + '/suggest', {}, S.media.lease); }
        catch (e) { el.aerr.hidden = false; el.aerr.textContent = e.message; }
    }

    function copyText(t) {
        if (navigator.clipboard && window.isSecureContext) { navigator.clipboard.writeText(t).catch(function () {}); return; }
        var ta = document.createElement('textarea');
        ta.value = t; ta.style.position = 'fixed'; ta.style.opacity = '0';
        document.body.appendChild(ta); ta.select();
        try { document.execCommand('copy'); } catch (e) {}
        ta.remove();
    }

    function assistEnded() {
        stopAssist();
        el.sugg.hidden = true;
        if (Object.keys(A.lines).length && !A.endShown) {
            A.endShown = true;
            var p = document.createElement('p');
            p.className = 'pb-done small';
            p.textContent = '通话结束。对照稿已存进这家店的通话记录。';
            el.lines.appendChild(p);
            scrollLines();
        } else if (!Object.keys(A.lines).length) {
            el.assist.hidden = true;
        }
    }

    async function release() {
        var media = S.media, audio = S.audio, mic = S.mic;
        S.media = S.audio = S.mic = null;
        if (audio) audio.close();
        if (mic) mic.getTracks().forEach(function (t) { t.stop(); });
        if (media) { try { await req('DELETE', '/api/phone/media/' + encodeURIComponent(media.media_id), undefined, media.lease); } catch (e) {} }
    }

    async function start(target) {
        build();
        openPanel();
        if (busy()) { toast('正在打电话，先挂断这一通', true); return; }
        reset();
        S.target = target;
        S.phase = 'preparing';
        el.name.textContent = target.label || '电话';
        el.num.textContent = '+' + target.code + ' ' + localPart(target, true);
        note('');
        paint('正在打开麦克风…', 'wait');
        clock();
        try {
            var cfg = await req('GET', '/api/phone/config');
            S.assistOn = !!cfg.assist;
            if (!cfg.enabled) throw new Error('还没接上网页电话：到「设置 → 网页电话」填好 HiDeck 地址和账号');
            var canMic = window.isSecureContext && navigator.mediaDevices && navigator.mediaDevices.getUserMedia;
            var warn = '';
            if (canMic) {
                try {
                    S.mic = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true }, video: false });
                } catch (e) {
                    throw new Error(e && e.name === 'NotAllowedError' ? '浏览器没给麦克风权限：点地址栏左边的图标，把麦克风改成「允许」再拨' : '打不开麦克风：' + (e.message || e.name));
                }
            } else {
                warn = '这个网址不是 https，浏览器不让用麦克风：这次只能听，对方听不到你。';
            }
            if (cfg.test_mode) warn = (warn ? warn + ' ' : '') + '试用模式：只能拨白名单里的号码。';
            note(warn);
            if (S.aborted) return finishLocal('已取消');
            paint('正在接通声音…', 'wait');
            S.media = await req('POST', '/api/phone/media', { receive_only: !S.mic });
            S.audio = new Audio2(function () { if (busy()) note('声音通道断了：15 秒内没恢复，这通电话会自动挂断', true); });
            var proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
            await S.audio.open(proto + '//' + location.host + '/api/phone/media/' + encodeURIComponent(S.media.media_id) + '/ws?lease=' + encodeURIComponent(S.media.lease), S.mic);
            if (S.aborted) return finishLocal('已取消');
            S.phase = 'dialing';
            paint('正在拨号…', 'wait');
            var r = await req('POST', '/api/phone/calls', {
                account_id: target.accountId || 0, contact_id: target.contactId || 0,
                label: target.label || '', number: target.raw, dial_code: target.code,
                media_id: S.media.media_id, lease: S.media.lease, purpose: target.purpose || ''
            });
            el.goalshow.hidden = !target.purpose;
            el.goalshow.textContent = target.purpose ? '本次目的：' + target.purpose : '';
            S.call = r.call || {};
            S.logId = r.log_id || 0;
            if (r.display || r.number) el.num.textContent = r.display || r.number;
            S.phase = 'active';
            if (S.aborted) { S.aborted = false; return hangup(); }
            onCall(S.call);
            S.poll = setInterval(pollActive, 1000);
            S.tick = setInterval(clock, 1000);
        } catch (e) {
            await release();
            if (e.data && e.data.need_code) { target.code = ''; return pick(target); }
            S.phase = 'ended';
            paint(e.data && e.data.blocked ? '没有拨出' : '没打出去', 'bad');
            note(e.message, true);
        }
    }

    function onCall(call) {
        if (!call) return;
        S.call = Object.assign(S.call || {}, call);
        if (call.status === 'connected' && !S.connectedAt) { S.connectedAt = Date.now(); startAssist(); }
        paint(STATUS[call.status] || call.status || '…', call.status === 'connected' ? 'live' : 'wait');
        clock();
    }

    async function pollActive() {
        if (S.phase !== 'active' || !S.call || !S.media) return;
        try {
            var d = await req('GET', '/api/phone/calls/active', undefined, S.media.lease);
            var mine = (d.calls || []).filter(function (c) { return c.call_id === S.call.call_id; })[0];
            if (mine && ACTIVE[mine.status]) { S.misses = 0; onCall(mine); return; }
            if (++S.misses >= 2 || mine) await finished();
        } catch (e) { /* 网络抖一下不算挂断，下一秒再看 */ }
    }

    async function hangup() {
        if (S.phase === 'preparing' || (S.phase === 'dialing' && !S.call)) { S.aborted = true; paint('正在取消…', 'wait'); return; }
        if (!busy() || !S.call) return;
        el.hang.disabled = true;
        try { await req('DELETE', '/api/phone/calls/' + encodeURIComponent(S.call.call_id), undefined, S.media && S.media.lease); }
        catch (e) { if (e.status !== 404) note('挂断失败：' + e.message, true); }
        finally { el.hang.disabled = false; }
        await finished();
    }

    async function finishLocal(text) {
        await release();
        S.phase = 'ended';
        paint(text, 'done');
    }

    // 电话结束：关声音、取 HiDeck 的最终结果（接没接、打了多久）。
    async function finished() {
        if (S.phase === 'ended') return;
        S.phase = 'ended';
        clearInterval(S.poll); clearInterval(S.tick);
        var local = S.connectedAt ? (Date.now() - S.connectedAt) / 1000 : 0;
        S.connectedAt = 0;
        S.endedSec = local;
        paint('已结束', 'done');
        clock();
        assistEnded();
        await release();
        if (!S.logId) return;
        for (var i = 0; i < 3; i++) {
            try {
                var d = await req('POST', '/api/phone/logs/' + S.logId + '/sync');
                var log = d.log || {};
                if (log.ended_at || !ACTIVE[log.status]) {
                    if (log.duration_seconds) S.endedSec = log.duration_seconds;
                    var view = d.view || {};
                    paint(endText(log, view), log.status === 'failed' ? 'bad' : 'done');
                    clock();
                    if (log.error) note(log.error, true);
                    refreshCalls(S.target && S.target.accountId);
                    return;
                }
            } catch (e) {}
            await new Promise(function (r) { setTimeout(r, 1500); });
        }
    }

    // 客户详情还开着同一家店时，把「通话记录」刷新一下。
    async function refreshCalls(accountId) {
        var cp = document.getElementById('cp');
        if (!accountId || !cp || +cp.dataset.account !== +accountId) return;
        try {
            var r = await fetch('/customers/' + accountId + '?partial=1', { credentials: 'same-origin' });
            if (!r.ok) return;
            var doc = new DOMParser().parseFromString(await r.text(), 'text/html');
            var fresh = doc.getElementById('cp-calls'), old = document.getElementById('cp-calls');
            if (fresh && old) { old.innerHTML = fresh.innerHTML; old.hidden = fresh.hidden; }
        } catch (e) {}
    }

    function endText(log, view) {
        if (log.status === 'completed' && log.end_reason === 'local_hangup' && log.duration_seconds) return '已挂断';
        if (log.status === 'completed' && log.end_reason === 'remote_bye' && log.duration_seconds) return '对方已挂断';
        return view.Result || '已结束';
    }

    // 通话记录里的「文字稿」
    var tdlg = null;
    async function showTranscript(id) {
        if (!tdlg) {
            tdlg = document.createElement('dialog');
            tdlg.className = 'modal';
            tdlg.style.width = 'min(640px, calc(100vw - 32px))';
            tdlg.innerHTML = '<div class="modal-body stack"><div class="modal-head"><h2 class="pb-t-title">通话文字稿</h2><button type="button" class="icon-btn" aria-label="关闭">✕</button></div>' +
                '<div class="pb-t-body stack-sm"></div></div>';
            tdlg.querySelector('.icon-btn').addEventListener('click', function () { tdlg.close(); });
            document.body.appendChild(tdlg);
        }
        var body = tdlg.querySelector('.pb-t-body');
        body.innerHTML = '<p class="small muted">载入中…</p>';
        tdlg.showModal();
        try {
            var d = await req('GET', '/api/phone/logs/' + encodeURIComponent(id) + '/transcript');
            var v = d.view || {};
            tdlg.querySelector('.pb-t-title').textContent = '通话文字稿 · ' + (v.Who || '') + (v.When ? ' · ' + v.When : '');
            body.innerHTML = '';
            if (!d.lines || !d.lines.length) { body.innerHTML = '<p class="small muted">这通电话没有文字稿。</p>'; return; }
            d.lines.forEach(function (l) {
                var div = document.createElement('div');
                div.className = 'pb-line' + (l.who === 'me' ? ' is-me' : '');
                div.innerHTML = '<div class="pb-meta tiny muted"></div><div class="pb-text"></div><div class="pb-trans"></div>';
                div.querySelector('.pb-meta').textContent = whoLabel(l) + ' · ' + mmss(l.at_ms);
                div.querySelector('.pb-text').textContent = l.text;
                fillTrans(div.querySelector('.pb-trans'), l, false);
                body.appendChild(div);
            });
        } catch (e) { body.innerHTML = ''; var p = document.createElement('p'); p.className = 'small danger-text'; p.textContent = e.message; body.appendChild(p); }
    }
    document.addEventListener('click', function (e) {
        var b = e.target.closest('.js-transcript');
        if (!b) return;
        e.preventDefault();
        showTranscript(b.dataset.log);
    });

    window.addEventListener('beforeunload', function (e) {
        if (busy()) { e.preventDefault(); e.returnValue = ''; }
    });

    document.addEventListener('click', function (e) {
        var b = e.target.closest('[data-call]');
        if (!b) return;
        e.preventDefault();
        var acc = b.closest('[data-account]');
        var store = acc && acc.dataset.name;
        var who = b.dataset.callLabel || '';
        pick({
            raw: b.dataset.call,
            code: b.dataset.callCc || '',
            label: who && store && who !== store ? who + ' · ' + store : (who || store || ''),
            accountId: acc ? +acc.dataset.account : 0,
            contactId: +(b.dataset.contact || 0)
        });
    });

    window.trackerPhone = { call: pick };
})();
