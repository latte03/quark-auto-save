package server

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"qas-poc/backup"
	"qas-poc/mcp"
	"qas-poc/notify"
	"qas-poc/quark"
)

const sessionCookie = "QUARK_AUTO_SAVE_SESSION"

type Options struct {
	ConfigPath  string
	DataDir     string
	StaticDir   string
	Version     string
	MCPReadOnly bool
	Logger      *log.Logger
	HTTP        *http.Client
}

type Server struct {
	store     *Store
	runs      *RunManager
	scheduler *Scheduler
	logger    *log.Logger
	http      *http.Client
	opts      Options
	// dataDir 是运行数据目录（downloads.json / runs / pansou 缓存都落在它下面）。
	dataDir string
	// pansou 是内置 pansou 的初始化状态；调用面见 handlers_links.go。
	pansou          pansouRuntime
	mux             *http.ServeMux
	mcp             *mcp.Server
	newClient       func(string) *quark.Client
	downloads       *downloadQueue
	notifications   *notify.DigestStore
	runLogs         *runLogStore
	watchState      *watchStateStore
	watchIdentityMu sync.Mutex
	taskStats       *taskStatsStore
	qr              *qrLogin
	// maintenance excludes a config restore from new runs and download batch
	// claims. A restore also checks both active sets after taking the write lock.
	maintenance     sync.RWMutex
	autoRestore     *backup.Snapshot
	cookiePersistMu sync.Mutex
}

func New(opts Options) (*Server, error) {
	logger := opts.Logger
	if logger == nil {
		logger = log.New(os.Stderr, "[qas] ", log.LstdFlags)
	}
	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = os.Getenv("TRIM_PKGVAR")
	}
	if dataDir == "" {
		dataDir = filepath.Dir(opts.ConfigPath)
	}
	autoRestore, restoreErr := maybeAutoRestore(opts.ConfigPath, dataDir, logger)
	if restoreErr != nil {
		logger.Printf("自动接回备份失败，继续使用当前配置: %v", restoreErr)
	}
	store, notice, err := OpenStore(opts.ConfigPath)
	if err != nil {
		return nil, err
	}
	store.configureBackup(backup.Options{
		ConfigPath:        opts.ConfigPath,
		DataDir:           dataDir,
		DownloadRootCheck: ValidateExternalBackupRoot,
	}, logger)
	store.snapshotStartup()
	client := opts.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	server := &Server{
		store:       store,
		runs:        NewRunManager(),
		logger:      logger,
		http:        client,
		opts:        opts,
		newClient:   quark.New,
		dataDir:     dataDir,
		autoRestore: autoRestore,
	}
	server.downloads = newDownloadQueue(logger)
	if invalid := store.InvalidDownloadPolicyFields(); len(invalid) > 0 {
		logger.Printf("下载策略旧值无效，本次运行使用默认值（不会改写配置）：%s", strings.Join(invalid, "、"))
	}
	server.downloads.applyDownloadPolicy(store.LocalDownload())
	server.downloads.SetClaimGate(func() func() {
		server.maintenance.RLock()
		return server.maintenance.RUnlock
	})
	if cookies := store.Cookies(); len(cookies) > 0 {
		server.downloads.setSessionCookie(cookies[0])
	}
	server.downloads.setOnCookieRefreshed(server.persistCookie)
	server.notifications = notify.NewDigestStore(
		filepath.Join(dataDir, notificationStateFileName),
		notify.New(server.alertWriter()),
		store.Push,
		logger.Printf,
	)
	// 事件告警：队列是进程级的，恢复自 downloads.json 的批次（下一行）可能在任何
	// 任务运行之前就 prepare 失败（存储空间还没挂载），所以先挂上告警配置；
	// run_exec 之后按当次配置重挂，只刷新同一个 emitter，不会出现两份各推一次。
	server.attachEventAlerts()
	server.downloads.attachPersistence(filepath.Join(dataDir, downloadsFileName), func() *quark.Client {
		// A restored batch has no client of its own; the console builds one from
		// whatever cookie is configured now.
		if cookies := server.store.Cookies(); len(cookies) > 0 {
			return server.clientFor(cookies[0])
		}
		return nil
	})
	server.qr = newQRLogin(client, logger)
	server.runLogs = newRunLogStore(filepath.Join(dataDir, "runs"))
	server.watchState = newWatchStateStore(filepath.Join(dataDir, "watch_state.json"))
	server.watchState.logger = logger
	if server.watchState.loadError != nil {
		logger.Printf("读取追更状态失败，本次使用空状态: %v", server.watchState.loadError)
	}
	server.taskStats = newTaskStatsStore(filepath.Join(dataDir, "task_stats.json"))
	server.runs.Logger = logger
	server.runs.OnFinish = func(run *Run) {
		if !run.Write {
			return
		}
		if err := server.runLogs.save(run, store.RunLogKeep()); err != nil {
			logger.Printf("保存运行日志失败: %v", err)
		}
		server.taskStats.record(run.View().Tasks)
	}
	server.scheduler = NewScheduler(server)
	if err := server.scheduler.Reload(); err != nil {
		logger.Printf("调度器加载失败: %v", err)
	}
	// 内置 pansou：按 search.pansou.mode 决定是否 Init。失败只降级 + warn，
	// 绝不会让控制台起不来（真正初始化/降级的细节见 handlers_links.go）。
	server.startPansou(store.Sources().PanSou)
	if notice.GeneratedPassword != "" {
		logger.Printf("已生成 WebUI 登录密码: %s（用户 %s，可在设置中查看）", notice.GeneratedPassword, store.Snapshot().Username)
	}
	server.routes()
	return server, nil
}

func (s *Server) Handler() http.Handler { return s.mux }

// ListenIPv6Enabled reports the operator's explicit IPv6 opt-in. The listener
// itself is created by cmdServe before Serve starts, so a change takes effect
// on the next process start (the settings page says so next to the switch).
func (s *Server) ListenIPv6Enabled() bool { return s.store.ListenIPv6() }

func (s *Server) routes() {
	mux := http.NewServeMux()
	// The MCP endpoint serves tool calls over Streamable HTTP and reaches the
	// API through this same mux in-process; build it before registering so it
	// can hold a reference.
	s.mcp = mcp.New(mcp.NewHandlerClient(mux, s.derivedAPIToken), mcp.Options{
		Version:  s.opts.Version,
		ReadOnly: s.opts.MCPReadOnly,
		Logger:   s.logger,
	})
	mux.Handle("POST /mcp", s.auth(s.mcp.HTTPHandler().ServeHTTP))
	// Without this the catch-all static route would serve the SPA for GET /mcp.
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "MCP 端点仅支持 POST", http.StatusMethodNotAllowed)
	})
	mux.HandleFunc("POST /api/quark/qr", s.auth(s.handleStartQuarkQR))
	mux.HandleFunc("GET /api/quark/qr/{id}", s.auth(s.handleQuarkQRStatus))
	mux.HandleFunc("GET /api/quark/account", s.auth(s.handleQuarkAccount))
	mux.HandleFunc("GET /api/session", s.handleSession)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/version", s.handleVersion)

	mux.HandleFunc("GET /api/config", s.auth(s.handleGetConfig))
	mux.HandleFunc("PUT /api/config", s.auth(s.handleUpdateConfig))
	mux.HandleFunc("POST /api/magic/rename", s.auth(s.handleRenameMagic))
	mux.HandleFunc("GET /api/tasks", s.auth(s.handleTasks))
	mux.HandleFunc("POST /api/tasks", s.auth(s.handleCreateTask))
	mux.HandleFunc("PUT /api/tasks/{index}", s.auth(s.handleUpdateTask))
	mux.HandleFunc("POST /api/tasks/{index}/archive", s.auth(s.handleArchiveTask))
	mux.HandleFunc("DELETE /api/tasks/{index}", s.auth(s.handleDeleteTask))

	mux.HandleFunc("POST /api/run", s.auth(s.handleRun))
	mux.HandleFunc("POST /api/sign", s.auth(s.handleSign))
	mux.HandleFunc("POST /api/notify/test", s.auth(s.handleNotifyTest))
	mux.HandleFunc("GET /api/runs", s.auth(s.handleRuns))
	mux.HandleFunc("GET /api/runs/latest", s.auth(s.handleLatestRun))
	mux.HandleFunc("GET /api/runs/{id}", s.auth(s.handleGetRun))
	mux.HandleFunc("GET /api/runs/{id}/log", s.auth(s.handleRunLog))
	mux.HandleFunc("GET /api/runs/{id}/stream", s.auth(s.handleRunStream))
	mux.HandleFunc("GET /api/status", s.auth(s.handleStatus))

	mux.HandleFunc("GET /api/browse", s.auth(s.handleBrowse))
	mux.HandleFunc("GET /api/sources/detect", s.auth(s.handleDetectSources))
	mux.HandleFunc("POST /api/local/validate", s.auth(s.handleLocalValidate))
	mux.HandleFunc("GET /api/local/authorized", s.auth(s.handleLocalAuthorized))
	mux.HandleFunc("GET /api/local/browse", s.auth(s.handleLocalBrowse))
	mux.HandleFunc("GET /api/downloads", s.auth(s.handleDownloads))
	mux.HandleFunc("POST /api/downloads/clear", s.auth(s.handleClearDownloads))
	mux.HandleFunc("POST /api/downloads/{id}/pause", s.auth(s.handlePauseDownload))
	mux.HandleFunc("POST /api/downloads/{id}/resume", s.auth(s.handleResumeDownload))
	mux.HandleFunc("POST /api/downloads/{id}/cancel", s.auth(s.handleCancelDownload))
	mux.HandleFunc("POST /api/files/delete", s.auth(s.handleDeleteFile))
	mux.HandleFunc("POST /api/files/rename", s.auth(s.handleRenameFile))
	mux.HandleFunc("POST /api/files/mkdir", s.auth(s.handleMkdir))
	mux.HandleFunc("POST /api/share/validate", s.auth(s.handleValidateShare))
	mux.HandleFunc("POST /api/share/detail", s.auth(s.handleShareDetail))
	mux.HandleFunc("POST /api/rename/preview", s.auth(s.handleRenamePreview))
	mux.HandleFunc("GET /api/search", s.auth(s.handleSearch))

	// Routes added by other workstreams live in routes_extra.go so two agents
	// never edit this file's route table at the same time.
	s.registerExtraRoutes(mux)

	mux.HandleFunc("/", s.handleStatic)
	s.mux = mux
}
