// 找新客户：显示最近的任务，隔几秒刷新一次进度。
(function () {
    var box = document.getElementById('discovery-jobs'), timer = null, loading = false, last = '';

    function pendingTotal() {
        return Array.from(box.querySelectorAll('[data-pending]')).map(function (r) { return r.dataset.job + ':' + r.dataset.pending; }).join();
    }
    function schedule() {
        clearTimeout(timer);
        if (box.querySelector('[data-active="1"]')) timer = setTimeout(load, 3000);
    }
    async function load() {
        if (loading) return;
        loading = true;
        try {
            var resp = await fetch('/api/prospecting/jobs', { credentials: 'same-origin' });
            if (resp.status === 401) { location.reload(); return; }
            if (resp.ok) {
                var html = await resp.text(), before = pendingTotal();
                if (html === last) { loading = false; schedule(); return; } // 没变就不换，免得正要点的按钮被换掉
                last = html;
                var open = Array.from(box.querySelectorAll('details[open]')).map(function (d) { return d.closest('[data-job]').dataset.job; });
                box.innerHTML = html;
                open.forEach(function (id) { var d = box.querySelector('[data-job="' + id + '"] details'); if (d) d.open = true; });
                if (pendingTotal() !== before) await window.refreshLeads();
            }
        } catch (e) { /* 断网时下次再取 */ }
        loading = false;
        schedule();
    }
    window.reloadJobs = load;

    box.addEventListener('click', async function (e) {
        var b = e.target.closest('[data-job-do]');
        if (!b || (b.dataset.ask && !confirm(b.dataset.ask))) return;
        busy(b, true, '请稍候…');
        try { toast((await api.post('/api/prospecting/jobs/' + b.closest('[data-job]').dataset.job + '/' + b.dataset.jobDo)).message); } catch (err) { toast(err.message, true); }
        busy(b, false);
        load();
    });

    document.getElementById('start-job-btn').addEventListener('click', async function () {
        var btn = this, val = function (id) { return document.getElementById(id).value; };
        busy(btn, true, '正在开始…');
        try {
            await api.post('/api/prospecting/jobs', {
                country: val('country'), region: val('region'),
                max_results: parseInt(val('max_results'), 10) || 20,
                min_fit_score: parseInt(val('min_fit'), 10) || 7,
                min_worth_score: parseInt(val('min_worth'), 10) || 7
            });
            toast('开始找了，可以离开这个页面，进度会留着');
        } catch (err) { toast(err.message, true); }
        busy(btn, false);
        load();
    });
    schedule();
})();
