// escText 来自 /static/ai-markdown.js，页面里先加载它。
let rateChart, timelineChart;
let campaignsData = [];

function fmtRate(v) {
    return (v || 0).toFixed(1) + '%';
}

function fmtMinutes(m) {
    if (m == null) return '-';
    if (m < 60) return Math.round(m) + ' 分钟';
    return (m / 60).toFixed(1) + ' 小时';
}

function fmtDate(iso) {
    if (!iso) return '-';
    const d = new Date(iso);
    return d.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
}

async function loadOverview() {
    const resp = await fetch('/api/analytics/overview');
    const data = await resp.json();
    if (!resp.ok) return;

    const ov = data.overview;
    document.getElementById('ov-campaigns').textContent = ov.total_campaigns;
    document.getElementById('ov-sent').textContent = ov.total_sent;
    document.getElementById('ov-read').textContent = ov.total_read;
    document.getElementById('ov-rate').textContent = fmtRate(ov.overall_read_rate);

    const providers = data.provider_stats;
    if (providers && providers.length > 0) {
        document.getElementById('providers-card').style.display = 'block';
        const tbody = document.getElementById('providers-body');
        tbody.innerHTML = '';
        providers.forEach(p => {
            const tr = document.createElement('tr');
            
            let statusBadge = '<span class="badge badge-success">正常</span>';
            if (p.total_sent > 10 && p.read_rate === 0) {
                statusBadge = '<span class="badge badge-warning">高危: 可能进垃圾箱</span>';
            } else if (p.read_rate < 5) {
                statusBadge = '<span class="badge badge-muted">送达/打开不佳</span>';
            }

            tr.innerHTML =
                '<td><strong>' + escText(p.provider) + '</strong></td>' +
                '<td>' + p.total_sent + '</td>' +
                '<td>' + p.total_read + '</td>' +
                '<td>' + fmtRate(p.read_rate) + '</td>' +
                '<td>' + statusBadge + '</td>';
            tbody.appendChild(tr);
        });
    }
}

async function loadCampaigns() {
    const resp = await fetch('/api/analytics/campaigns');
    const data = await resp.json();
    if (!resp.ok) return;
    campaignsData = data.campaigns || [];

    const tbody = document.getElementById('campaigns-body');
    tbody.innerHTML = '';
    campaignsData.forEach(c => {
        const tr = document.createElement('tr');
        tr.style.cursor = 'pointer';
        tr.innerHTML =
            '<td>' + escText(c.name) + '</td>' +
            '<td class="hide-md">' + escText(c.subject) + '</td>' +
            '<td>' + c.sent + '</td>' +
            '<td>' + c.read + '</td>' +
            '<td>' + fmtRate(c.read_rate) + '</td>' +
            '<td class="hide-sm">' + fmtMinutes(c.avg_read_minutes) + '</td>' +
            '<td class="hide-lg">' + fmtDate(c.created_at) + '</td>' +
            '<td><a href="/campaigns/' + c.id + '" class="link">详情</a></td>';
        tr.addEventListener('click', function(e) {
            if (e.target.tagName !== 'A') window.location.href = '/campaigns/' + c.id;
        });
        tbody.appendChild(tr);
    });

    renderRateChart();
    populateTimelineSelect();
}

function renderRateChart() {
    const ctx = document.getElementById('rate-chart');
    const labels = campaignsData.map(c => c.name);
    const rates = campaignsData.map(c => c.read_rate || 0);

    if (rateChart) rateChart.destroy();
    rateChart = new Chart(ctx, {
        type: 'bar',
        data: {
            labels: labels,
            datasets: [{
                label: '已读率 %',
                data: rates,
                backgroundColor: '#4361ee'
            }]
        },
        options: {
            responsive: true,
            maintainAspectRatio: false,
            plugins: { legend: { display: false } },
            scales: { y: { beginAtZero: true, max: 100 } }
        }
    });
}

function populateTimelineSelect() {
    const sel = document.getElementById('timeline-select');
    sel.innerHTML = '';
    campaignsData.forEach(c => {
        const opt = document.createElement('option');
        opt.value = c.id;
        opt.textContent = c.name;
        sel.appendChild(opt);
    });
    if (campaignsData.length > 0) {
        loadTimeline(campaignsData[0].id);
    }
    sel.onchange = function() { loadTimeline(this.value); };
}

async function loadTimeline(campaignId) {
    const resp = await fetch('/api/analytics/campaigns/' + campaignId + '/timeline');
    const data = await resp.json();
    if (!resp.ok) return;

    const points = data.timeline || [];
    const ctx = document.getElementById('timeline-chart');
    if (timelineChart) timelineChart.destroy();
    timelineChart = new Chart(ctx, {
        type: 'line',
        data: {
            labels: points.map(p => p.bucket),
            datasets: [{
                label: '打开次数',
                data: points.map(p => p.count),
                borderColor: '#4361ee',
                tension: 0.3,
                fill: false
            }]
        },
        options: {
            responsive: true,
            maintainAspectRatio: false,
            plugins: { legend: { display: false } },
            scales: { x: { ticks: { maxRotation: 45, minRotation: 45 } } }
        }
    });
}

document.getElementById('insights-btn').addEventListener('click', async function() {
    const btn = this;
    btn.disabled = true;
    btn.textContent = '分析中...';
    try {
        const resp = await fetch('/api/analytics/insights', { method: 'POST' });
        const data = await resp.json();
        if (!resp.ok) {
            alert(data.error || '分析失败');
            return;
        }
        renderAIMarkdown(data.result, 'insights-content');
        document.getElementById('insights-result').style.display = 'block';
    } catch (e) {
        alert('请求失败: ' + e.message);
    } finally {
        btn.disabled = false;
        btn.textContent = 'AI 历史洞察';
    }
});

loadOverview();
loadCampaigns();

window.resizeCharts = function() {
    if (rateChart) rateChart.resize();
    if (timelineChart) timelineChart.resize();
};
