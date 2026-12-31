// 回信页：转给销售。
(function () {
    // 每次转发一个号。没收到回应时号不变，再点也不会多发一封。
    function newToken() { return Array.from(crypto.getRandomValues(new Uint8Array(16)), function (b) { return b.toString(16).padStart(2, '0'); }).join(''); }
    var token = newToken(), sending = false;

    async function refresh() {
        try {
            var r = await fetch(location.pathname + location.search, { credentials: 'same-origin' });
            if (!r.ok) throw new Error();
            var doc = new DOMParser().parseFromString(await r.text(), 'text/html');
            document.getElementById('reply-forward').replaceWith(doc.getElementById('reply-forward'));
        } catch (e) { toast('页面没刷新，请手动刷新看结果', true); }
    }
    document.addEventListener('change', function (e) {
        if (!e.target.matches('#forward-form [name=pick]')) return;
        var box = e.target.form.querySelector('[data-other]');
        box.hidden = !!e.target.value;
        if (!box.hidden) box.querySelector('input').focus();
    });
    document.addEventListener('submit', async function (e) {
        var form = e.target;
        if (form.id !== 'forward-form') return;
        e.preventDefault();
        if (sending) return;
        var f = form.elements, to = (f.pick && f.pick.value) || f.other.value.trim();
        if (!to) { toast('填销售的邮箱', true); f.other.focus(); return; }
        if (!confirm('把这封回信转给 ' + to + '？')) return;
        var btn = form.querySelector('[type=submit]'), note = f.note.value;
        sending = true; busy(btn, true, '正在发');
        var send = function (again) { return api.post('/api/replies/' + form.dataset.id + '/forward', { to: to, note: note, token: token, again: again }); };
        try {
            var d;
            try { d = await send(false); } catch (err) {
                if (!err.data || !err.data.confirm) throw err;
                if (!confirm(err.data.confirm)) { sending = false; busy(btn, false); return; }
                d = await send(true);
            }
            toast(d.message);
            token = newToken();
            await refresh();
        } catch (err) {
            toast(err.message, true);
            busy(btn, false);
            // 服务端给了答复才换号；网络断了不知道发没发，留着原来的号。
            if (err.data) {
                token = newToken();
                await refresh();
                var now = document.getElementById('forward-form');
                if (now) {
                    document.getElementById('fwd-fold').open = true;
                    now.elements.note.value = note;
                    if (now.elements.pick && Array.from(now.elements.pick.options).some(function (o) { return o.value === to; })) now.elements.pick.value = to;
                    else { if (now.elements.pick) now.elements.pick.value = ''; now.elements.other.value = to; now.querySelector('[data-other]').hidden = false; }
                }
            }
        }
        sending = false;
    });
})();
