// 选附件：选好就一个个传上去，拿到编号放进表单的 attachment 里。模板在 _attachments.html。
(function () {
    function size(n) {
        if (n >= 1048576) return (n / 1048576).toFixed(1).replace(/\.0$/, '') + ' MB';
        return n >= 1024 ? Math.round(n / 1024) + ' KB' : n + ' 字节';
    }
    function items(box) { return Array.from(box.querySelectorAll('.js-att-list li')); }
    function total(box) { return items(box).reduce(function (s, li) { return s + (+li.dataset.size || 0); }, 0); }
    function row(box, name, bytes, note) {
        const li = document.createElement('li');
        li.dataset.size = bytes;
        li.innerHTML = '<span class="att-name"></span><span class="tiny muted nowrap"></span><button type="button" class="icon-btn js-att-del">✕</button>';
        li.children[0].textContent = name;
        li.children[1].textContent = note || size(bytes);
        li.children[2].setAttribute('aria-label', '去掉 ' + name);
        box.querySelector('.js-att-list').appendChild(li);
        return li;
    }
    function done(li, a) {
        const id = document.createElement('input');
        id.type = 'hidden'; id.name = 'attachment'; id.value = a.id;
        li.prepend(id);
        li.querySelector('.att-name').textContent = a.name;
        li.querySelector('.tiny').textContent = size(a.size);
        li.dataset.size = a.size;
        li.classList.remove('is-up');
    }
    async function add(box, files) {
        const max = +box.dataset.max, all = +box.dataset.total;
        const jobs = [], bad = [];
        files.forEach(function (f) {
            if (f.size > max) { bad.push('「' + f.name + '」太大，单个附件不能超过 ' + size(max)); return; }
            if (total(box) + f.size > all) { bad.push('加上「' + f.name + '」就超过一封信 ' + size(all) + ' 的上限了'); return; }
            const li = row(box, f.name, f.size, '等着上传');
            li.classList.add('is-up');
            jobs.push([f, li]);
        });
        for (const [f, li] of jobs) {
            if (!li.isConnected) continue;
            li.querySelector('.tiny').textContent = '上传中…';
            const fd = new FormData();
            fd.append('file', f);
            try { done(li, await api.post('/api/attachments', fd)); }
            catch (e) { li.remove(); bad.push(e.message.includes(f.name) ? e.message : '「' + f.name + '」没传上去：' + e.message); }
        }
        if (bad.length) toast(bad.join('；'), true);
    }
    document.addEventListener('change', function (e) {
        if (!e.target.classList.contains('js-att-input')) return;
        add(e.target.closest('.att-box'), Array.from(e.target.files));
        e.target.value = '';
    });
    document.addEventListener('click', function (e) {
        const b = e.target.closest('.js-att-del');
        if (b) b.closest('li').remove();
    });
    // 没传完就提交，附件会漏掉。
    document.addEventListener('submit', function (e) {
        if (e.target.querySelector('.att-box .is-up')) { e.preventDefault(); e.stopImmediatePropagation(); toast('附件还没传完，等一下再点', true); }
    }, true);

    window.AttachBox = {
        ids: function (box) { return box ? Array.from(box.querySelectorAll('input[name="attachment"]')).map(function (x) { return +x.value; }) : []; },
        uploading: function (box) { return !!box && !!box.querySelector('.is-up'); },
        list: function (box) {
            return items(box).filter(function (li) { return li.querySelector('input'); }).map(function (li) {
                return { id: +li.querySelector('input').value, name: li.querySelector('.att-name').textContent, size: +li.dataset.size };
            });
        },
        fill: function (box, list) {
            box.querySelector('.js-att-list').textContent = '';
            (list || []).forEach(function (a) { done(row(box, a.name, a.size), a); });
        },
    };
})();
