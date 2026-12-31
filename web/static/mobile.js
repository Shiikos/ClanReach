(function() {
    var mq = window.matchMedia('(max-width: 900px)');
    var menuBtn = null;
    var backdrop = null;
    var sidebar = null;

    function closeSidebar() {
        if (!sidebar) return;
        sidebar.classList.remove('open');
        if (backdrop) backdrop.classList.remove('open');
        document.body.style.overflow = '';
    }

    function openSidebar() {
        if (!sidebar) return;
        sidebar.classList.add('open');
        if (backdrop) backdrop.classList.add('open');
        document.body.style.overflow = 'hidden';
    }

    function toggleSidebar() {
        if (!sidebar) return;
        if (sidebar.classList.contains('open')) {
            closeSidebar();
        } else {
            openSidebar();
        }
    }

    function setupMobileNav() {
        sidebar = document.querySelector('.sidebar');
        if (!sidebar) return;

        if (!menuBtn) {
            menuBtn = document.createElement('button');
            menuBtn.type = 'button';
            menuBtn.className = 'mobile-menu-btn';
            menuBtn.setAttribute('aria-label', '打开菜单');
            menuBtn.innerHTML = '<svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><line x1="3" y1="6" x2="21" y2="6"></line><line x1="3" y1="12" x2="21" y2="12"></line><line x1="3" y1="18" x2="21" y2="18"></line></svg>';
            menuBtn.addEventListener('click', toggleSidebar);
            document.body.appendChild(menuBtn);
        }

        if (!backdrop) {
            backdrop = document.createElement('div');
            backdrop.className = 'sidebar-backdrop';
            backdrop.addEventListener('click', closeSidebar);
            document.body.appendChild(backdrop);
        }

        sidebar.querySelectorAll('.nav-link').forEach(function(link) {
            link.addEventListener('click', closeSidebar);
        });
    }

    function teardownMobileNav() {
        closeSidebar();
        if (menuBtn) {
            menuBtn.style.display = 'none';
        }
    }

    function showMobileNav() {
        setupMobileNav();
        if (menuBtn) menuBtn.style.display = 'flex';
    }

    function setupDropdowns() {
        document.querySelectorAll('.action-dropdown').forEach(function(dropdown) {
            var btn = dropdown.querySelector('button');
            if (!btn || btn.dataset.dropdownBound) return;
            btn.dataset.dropdownBound = '1';
            btn.addEventListener('click', function(e) {
                if (!mq.matches) return;
                e.stopPropagation();
                var wasOpen = dropdown.classList.contains('open');
                document.querySelectorAll('.action-dropdown.open').forEach(function(d) {
                    d.classList.remove('open');
                });
                if (!wasOpen) dropdown.classList.add('open');
            });
        });

        if (!document.body.dataset.dropdownDocBound) {
            document.body.dataset.dropdownDocBound = '1';
            document.addEventListener('click', function() {
                if (!mq.matches) return;
                document.querySelectorAll('.action-dropdown.open').forEach(function(d) {
                    d.classList.remove('open');
                });
            });
        }
    }

    function onMediaChange() {
        if (mq.matches) {
            showMobileNav();
        } else {
            teardownMobileNav();
            document.querySelectorAll('.action-dropdown.open').forEach(function(d) {
                d.classList.remove('open');
            });
        }
    }

    function init() {
        onMediaChange();
        setupDropdowns();
        window.addEventListener('resize', function() {
            onMediaChange();
            if (typeof window.resizeCharts === 'function') {
                window.resizeCharts();
            }
        });
        if (mq.addEventListener) {
            mq.addEventListener('change', onMediaChange);
        } else if (mq.addListener) {
            mq.addListener(onMediaChange);
        }
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
