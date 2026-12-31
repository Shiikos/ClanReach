// 设置里的自动备份。
(function () {
    var box = document.getElementById('backup-status'), form = document.getElementById('backup-form'), now = document.getElementById('backup-now');
    function running() { return !!box.querySelector('[data-running="1"]'); }
    function schedule() {
        now.disabled = running();
        if (running()) setTimeout(load, 2000);
    }
    async function load() {
        try {
            var resp = await fetch('/api/settings/backup/status', { credentials: 'same-origin' });
            if (resp.status === 401) { location.reload(); return; }
            if (resp.ok) box.innerHTML = await resp.text();
        } catch (e) { /* 断网时下次再取 */ }
        schedule();
    }
    now.addEventListener('click', async function () {
        now.disabled = true;
        try { toast((await api.post('/api/settings/backup/run')).message); } catch (err) { toast(err.message, true); }
        load();
    });
    form.addEventListener('submit', async function (e) {
        e.preventDefault();
        var f = form.elements;
        try { toast((await api.post('/api/settings/backup', { on: f.on.checked, time: f.time.value, keep: +f.keep.value })).message); } catch (err) { toast(err.message, true); }
    });
    box.addEventListener('click', async function (e) {
        var b = e.target.closest('[data-download]');
        if (!b) return;
        try { location.href = (await sensitive(function () { return api.post('/api/settings/backup/download', { name: b.dataset.download }); })).url; } catch (err) { toast(err.message, true); }
    });
    schedule();
})();
