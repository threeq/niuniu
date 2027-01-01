package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/consent"
	"github.com/niuniu-dev/niuniu/internal/dataconn"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/imageopt"
	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/imbot/dingtalk"
	"github.com/niuniu-dev/niuniu/internal/imbot/lark"
	"github.com/niuniu-dev/niuniu/internal/imbot/telegram"
	"github.com/niuniu-dev/niuniu/internal/imbot/wechat"
	"github.com/niuniu-dev/niuniu/internal/imbot/wework"
	"github.com/niuniu-dev/niuniu/internal/integration"
	"github.com/niuniu-dev/niuniu/internal/integration/crypto"
	"github.com/niuniu-dev/niuniu/internal/kbindex"
	"github.com/niuniu-dev/niuniu/internal/mfapolicy"
	"github.com/niuniu-dev/niuniu/internal/nodegateway"
	"github.com/niuniu-dev/niuniu/internal/nodejoin"
	"github.com/niuniu-dev/niuniu/internal/notify"
	"github.com/niuniu-dev/niuniu/internal/registry"
	"github.com/niuniu-dev/niuniu/internal/scheduler"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/niuniu-dev/niuniu/internal/telemetry"
	"github.com/niuniu-dev/niuniu/license"
)

type Server struct {
	engine     *gin.Engine
	cfg        *config.Config
	db         *sql.DB
	queries    *store.Queries
	frontendFS fs.FS

	// telemetryReporter is the anonymous personal-edition open-event reporter
	// (Epic #329 / #365). nil on vendor-hosted team edition (Auth.Enabled=true).
	// Held so the #366 /api/config setter can flip its live opt-out.
	telemetryReporter *telemetry.Reporter

	// Services
	projectSvc              *service.ProjectService
	botSvc                  *service.BotService
	botMemorySvc            *service.BotMemoryService
	botMemoryAutoSvc        *service.BotMemoryAutoCapture
	botMemoryLayersSvc      *service.BotMemoryLayersService
	botUpkeepCancel         context.CancelFunc
	botContextSvc           *service.BotContextService
	botAssetSvc             *service.BotAssetService
	botAutomationSvc        *service.BotAutomationService
	botConnectorSvc         *service.BotConnectorService
	botSkillSvc             *service.BotSkillService
	botPolicySvc            *service.BotPolicyService
	botSafetySvc            *service.BotSafetyService
	botObservabilitySvc     *service.BotObservabilityService
	projectSceneSvc         *service.ProjectSceneService
	repositorySvc           *service.RepositoryService
	memoryMaintBoard        service.MaintBoard
	checkpointSvc           *service.CheckpointService
	sessionSvc              *service.SessionService
	localRunnerSvc          *service.LocalRunnerService
	nodeSvc                 *service.NodeService
	nodeExecSvc             *service.NodeExecutionService
	nodeGateway             *nodegateway.Gateway
	nodeJoinMgr             *nodejoin.Manager
	serverMu                sync.RWMutex
	localBaseURL            string
	worktreeSvc             *service.WorktreeService
	agentMgr                *service.AgentManager
	reviewSvc               *service.ReviewService
	gitOpsSvc               *service.GitOpsService
	directorySvc            *service.DirectoryService
	systemDepsSvc           *service.SystemDepsService
	agentProxy              *agentproxy.AgentProxy
	agentFileSvc            *service.AgentService
	quickActionSvc          *service.QuickActionService
	envPresetSvc            *service.EnvPresetService
	envAccountSvc           *service.EnvAccountService
	envProviderSvc          *service.EnvProviderService
	modelBudgetSvc          *service.ModelBudgetService
	capabilityBackendSvc    *service.CapabilityBackendService
	sceneSvc                *service.SceneService
	sceneSeeder             *service.SceneSeeder
	sceneLayerSvc           *service.SceneLayerService
	sceneProjector          *service.SceneProjector
	sceneMatcher            *service.SceneMatcher
	pluginInstaller         *service.PluginInstaller
	marketplaceManager      *service.MarketplaceManager
	skillManager            *service.SkillManager
	agentRegistry           *registry.AgentRegistry
	agentRegistryHandler    *api.AgentRegistryHandler
	scheduler               *scheduler.Scheduler
	scheduleOverviewSvc     *service.ScheduleOverviewService
	scheduleOverviewHandler *api.ScheduleOverviewHandler
	notifyHub               *notify.NotificationHub
	notifyHandler           *api.NotifyHandler
	mcpGenerator            *service.MCPConfigGenerator
	mcpRegistry             *service.ClaudeMCPRegistry
	mcpDetector             *service.WorkspaceMCPDetector
	teamHandler             *api.TeamHandler
	sessionMessageSvc       *service.SessionMessageService
	sessionMessageHandler   *api.SessionMessageHandler
	memorySvc               *service.MemoryService
	unifiedMemorySvc        *service.UnifiedMemoryService
	memoryHandler           *api.MemoryHandler
	spillSvc                *service.SpillService
	spillHandler            *api.SpillHandler
	cleanupSvc              *service.SessionCleanupService
	cleanupHandler          *api.SessionCleanupHandler

	// External credential management (encrypted token storage).
	intgKeyring          *crypto.Keyring
	extCredSvc           *service.ExternalCredentialService
	extCredHandler       *api.ExternalCredentialHandler
	extSourceSvc         *service.ExternalSourceService
	credUsagePolicySvc   *service.CredentialUsagePolicyService
	gitRemoteCredSvc     *service.GitRemoteCredentialService
	gitRemoteCredHandler *api.GitRemoteCredentialHandler

	// External API proxy — replacement for the old L4 work-item tools
	// and all provider-specific adapters. Generic, schema-driven proxy
	// layer with auth injection + whitelist enforcement + audit logging.
	externalProviderSvc *service.ExternalProviderService
	externalProxySvc    *service.ExternalProxyService
	mcpGateway          *service.MCPGateway
	// Read side of the two integration audit tables (Epic #726 / #728).
	integrationAuditSvc *service.IntegrationAuditService
	// Operable capability descriptions (Epic #726 / #738): the "how to drive
	// this source" document shared by the MCP discovery surface, the SPA
	// visibility screen, and the workspace context injection.
	capabilitySvc *service.CapabilityService

	// Data integration (M1): owner-scoped SQL data sources + connector
	// registry/pool. Parallel to the HTTP external-proxy above; see
	// docs/superpowers/specs/2026-06-04-data-integration-and-dashboard-design.md
	dataconnRegistry     *dataconn.Registry
	dataconnPool         *dataconn.Pool
	dataSourceSvc        *service.DataSourceService
	dataSourceHandler    *api.DataSourceHandler
	knowledgeBaseHandler *api.KnowledgeBaseHandler
	dataProxySvc         *service.DataProxyService

	// Generic one-time credential links (issue #727): generalize the IM-Bot
	// onboarding link to provider credentials and data sources.
	credOnboardingSvc     *service.CredentialOnboardingService
	credOnboardingHandler *api.CredentialOnboardingHandler

	// Local credential proxy (issue #733): keeps scene-injected MCP credentials
	// out of the agent-readable workspace config by replacing them with an
	// opaque loopback pointer token.
	credProxySvc *service.CredProxyService

	// Data dashboards (M1): saved queries / dashboards / panels.
	dashboardSvc     *service.DashboardService
	dashboardHandler *api.DashboardHandler

	// Knowledge base (KB base1): owner-scoped knowledge stores + FTS index.
	kbIndexMgr *kbindex.Manager
	kbSvc      *service.KBService
	kbHandler  *api.KBHandler

	// IM Bot remote channels (Epic #555): project-level channel CRUD + pairing,
	// a ConnectorManager of per-channel outbound long connections, and an
	// event-bus dispatcher pushing outbound notifications.
	imbotSvc             *service.IMBotService
	integrationHealthSvc *service.IntegrationHealthService
	// integrationDraftSvc is the shared draft -> lint -> confirm -> publish ->
	// verify/rollback pipeline for both onboarding lines (Epic #726 / #734).
	integrationDraftSvc *service.IntegrationDraftService
	// connectionSvc is the one-sentence connection pipeline: credential ->
	// org grant -> project binding -> publish/probe, in the only order that
	// works. It reuses the draft pipeline for provider contracts.
	connectionSvc *service.ConnectionService
	// functionSvc is the sandbox operation-function runtime (Epic #726 / #739):
	// AI-authored functions that run in a throwaway OS-fenced process and reach
	// the outside world only through the proxy egress.
	functionSvc     *service.OperationFunctionService
	imbotHandler    *api.IMBotHandler
	imbotConnMgr    *imbot.ConnectorManager
	imbotDispatcher *service.IMBotDispatcher

	// Handlers
	projectHandler           *api.ProjectHandler
	botHandler               *api.BotHandler
	botGroupHandler          *api.BotGroupHandler
	repositoryHandler        *api.RepositoryHandler
	managedTaskHandler       *api.ManagedTaskHandler
	sessionHandler           *api.SessionHandler
	tokenUsageHandler        *api.TokenUsageHandler
	providerUsageHandler     *api.ProviderUsageHandler
	sessionMCPHandler        *api.SessionMCPHandler
	localRunnerHandler       *api.LocalRunnerHandler
	nodeHandler              *api.NodeHandler
	nodeJoinHandler          *api.NodeJoinHandler
	nodeGatewayHandler       *api.NodeGatewayHandler
	worktreeHandler          *api.WorktreeHandler
	agentHandler             *api.AgentHandler
	reviewHandler            *api.ReviewHandler
	gitOpsHandler            *api.GitOpsHandler
	directoryHandler         *api.DirectoryHandler
	systemDepsHandler        *api.SystemDepsHandler
	fsHandler                *api.FSHandler
	agentProxyHandler        *api.AgentProxyHandler
	slashCommandHandler      *api.SlashCommandHandler
	sessionOpsHandler        *api.SessionOpsHandler
	checkpointHandler        *api.CheckpointHandler
	videoProjectHandler      *api.VideoProjectHandler
	agentFileHandler         *api.AgentFileHandler
	promptGenHandler         *api.PromptGenHandler
	sessionTaskHandler       *api.SessionTaskHandler
	pinnedMessageHandler     *api.PinnedMessageHandler
	quickActionHandler       *api.QuickActionHandler
	queueHandler             *api.QueueHandler
	scheduleHandler          *api.ScheduleHandler
	healthHandler            *api.HealthHandler
	appUpdateHandler         *api.AppUpdateHandler
	configHandler            *api.ConfigHandler
	eventsHandler            *api.EventsHandler
	envPresetHandler         *api.EnvPresetHandler
	envAccountHandler        *api.EnvAccountHandler
	envProviderHandler       *api.EnvProviderHandler
	modelHandler             *api.ModelHandler
	capabilityBackendHandler *api.CapabilityBackendHandler
	sceneHandler             *api.SceneHandler
	workspaceSceneHandler    *api.WorkspaceSceneHandler
	pluginInstallHandler     *api.PluginInstallHandler
	skillsHandler            *api.SkillsHandler
	projectSceneHandler      *api.ProjectSceneHandler
	authHandler              *api.AuthHandler
	mfaHandler               *api.MFAHandler
	attachmentHandler        *api.AttachmentHandler
	fileTreeHandler          *api.FileTreeHandler
	relayHandler             *api.RelayHandler
	shellHandler             *api.ShellHandler
	cliLoginHandler          *api.CLILoginHandler
	autostartHandler         *api.AutostartHandler
	gitIdentitySvc           *service.GitIdentityService
	gitIdentityHandler       *api.GitIdentityHandler
	serverSettingsSvc        *service.ServerSettingsService
	adminSettingsHandler     *api.AdminSettingsHandler
	workspaceShareSvc        *service.SessionShareService
	sessionShareHandler      *api.SessionShareHandler
	sharePublicHandler       *api.SharePublicHandler
	licenseSvc               license.Gate
	licenseHandler           *api.LicenseHandler
	consentSvc               *consent.Service
	consentHandler           *api.ConsentHandler
	mfaPolicySvc             *mfapolicy.Service
	authzSvc                 *service.Authz
	eventBus                 *event.Bus

	relaySvc *service.RelayService

	orgSvc     *service.OrgService
	orgHandler *api.OrgHandler

	// Team-edition integration authorization approvals (issue #741).
	integrationApprovalSvc *service.IntegrationApprovalService
	projectMemberSvc       *service.ProjectMemberService
	approvalHandler        *api.IntegrationApprovalHandler
	meHandler              *api.MeHandler

	adminUserSvc     *service.AdminUserService
	adminUserHandler *api.AdminUserHandler

	userSvc      *service.UserService
	usersHandler *api.UsersHandler

	authSecret  string
	mcpSessions *service.MCPSessionService

	permService          *service.PermissionService
	mcpPermissionHandler *api.MCPPermissionHandler
	permissionHandler    *api.PermissionHandler

	askUserService    *service.AskUserService
	mcpAskUserHandler *api.MCPAskUserHandler
	askUserHandler    *api.AskUserHandler
}

// startApprovalEscalator runs the integration-approval timeout escalation loop.
// A dedicated ticker (not the 24h daily prune) so a request past its TTL is
// escalated within ~30 minutes. No-op outside team edition (empty queue).
func (s *Server) startApprovalEscalator() {
	svc := s.integrationApprovalSvc
	if svc == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		run := func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("approval escalation panicked", "recover", r)
				}
			}()
			// Compare against the same clock encoding Submit wrote with
			// (time.Now(), not UTC) so the expiry comparison stays consistent.
			n, err := svc.EscalateExpired(context.Background(), time.Now())
			if err != nil {
				slog.Warn("integration approval escalation failed", "err", err)
			} else if n > 0 {
				slog.Info("integration approvals escalated", "count", n)
			}
		}
		for {
			run()
			<-ticker.C
		}
	}()
}

// slogRecovery is a recovery middleware that logs panics using slog
func slogRecovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic recovered",
					"path", c.Request.URL.Path,
					"panic", r,
					"stack", string(debug.Stack()),
				)
				c.AbortWithStatusJSON(http.StatusInternalServerError, api.ErrorResponse{
					Error: api.ErrorDetail{
						Code:    "INTERNAL_ERROR",
						Message: "internal server error",
					},
				})
			}
		}()
		c.Next()
	}
}

// defaultAdminPassword is the built-in bootstrap password shipped as the
// config default (see config.SetDefaults, auth.users). Kept in sync with that
// default; the startup guard refuses to run a network-auth-enabled server while
// it is still in effect.
const defaultAdminPassword = "niuniu123"

// providerUsageRetention is how long subscription-platform history is kept:
// hourly token buckets and 429 rate-limit episodes are both pruned past this.
// Three months is what the feature was specified for — long enough to compare
// month-over-month spend per platform, short enough that the per-provider x
// per-hour grain does not grow without bound.
const providerUsageRetention = 90 * 24 * time.Hour

// redactQueryToken scrubs the value of auth-bearing query params (?token= /
// ?ws_token=) from a request path before it is logged. WS/SSE endpoints accept
// the JWT via query string, and gin's access log records the full path — without
// this the long-lived token would land in access logs, proxy logs, and any
// Referer-based trace.
func redactQueryToken(path string) string {
	i := strings.IndexByte(path, '?')
	if i < 0 {
		return path
	}
	base, raw := path[:i], path[i+1:]
	vals, err := url.ParseQuery(raw)
	if err != nil {
		return base + "?[redacted]"
	}
	redacted := false
	for _, k := range []string{"token", "ws_token"} {
		if vals.Has(k) {
			vals.Set(k, "REDACTED")
			redacted = true
		}
	}
	if !redacted {
		return path
	}
	return base + "?" + vals.Encode()
}

// redactingLogFormatter mirrors gin's default access-log line but scrubs auth
// tokens from the path (see redactQueryToken). Color codes resolve to empty
// strings in release mode / non-TTY output, matching gin's default behavior.
func redactingLogFormatter(p gin.LogFormatterParams) string {
	statusColor := p.StatusCodeColor()
	methodColor := p.MethodColor()
	resetColor := p.ResetColor()
	if p.Latency > time.Minute {
		p.Latency = p.Latency.Truncate(time.Second)
	}
	return fmt.Sprintf("[GIN] %v |%s %3d %s| %13v | %15s |%s %-7s %s %#v\n%s",
		p.TimeStamp.Format("2006/01/02 - 15:04:05"),
		statusColor, p.StatusCode, resetColor,
		p.Latency,
		p.ClientIP,
		methodColor, p.Method, resetColor,
		redactQueryToken(p.Path),
		p.ErrorMessage,
	)
}

func New(cfg *config.Config, db *sql.DB, frontendFS fs.FS) *Server {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.RedirectTrailingSlash = false
	// Trust X-Forwarded-For only from loopback + private ranges (a same-host
	// Caddy / docker-bridge reverse proxy). Gin's default trusts EVERY proxy,
	// which lets any client spoof X-Forwarded-For and defeat the per-IP login
	// rate limiter + IP lockout + audit trail. With this list, c.ClientIP()
	// falls back to the real RemoteAddr for direct public access and only honors
	// XFF injected by our trusted front proxy.
	if err := engine.SetTrustedProxies([]string{
		"127.0.0.1/8", "::1/128",
		"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7",
	}); err != nil {
		slog.Warn("failed to set trusted proxies; client IPs may be spoofable", "error", err)
	}
	engine.Use(gin.LoggerWithFormatter(redactingLogFormatter), slogRecovery())

	s := &Server{
		engine:     engine,
		cfg:        cfg,
		db:         db,
		queries:    store.NewQueries(db),
		frontendFS: frontendFS,
	}
	store.Migrate(db)

	authz := service.NewAuthz(s.queries, db)
	s.authzSvc = authz
	s.mcpSessions = service.NewMCPSessionService(s.queries)

	// Task intake (Epic #755): the pipeline is owned by IMBotService, whose
	// inbound handler is its first Source adapter. It needs no separate wiring
	// here — see service.NewIMBotService.

	// Event bus (initialized early — needed by KanbanService and others)
	s.eventBus = event.NewBus()

	// Notification hub for WebSocket push (initialized early — needed by services)
	s.notifyHub = notify.NewNotificationHub()

	// Permission service backs /mcp/permission-prompt and the chat-side
	// REST decisions (Tasks 4-6). Default 2h timeout matches the spec.
	s.permService = service.NewPermissionService(db, s.eventBus, s.notifyHub, 2*time.Hour)
	if err := s.permService.OnStartup(context.Background()); err != nil {
		slog.Warn("permission service: startup recovery failed", "err", err)
		// non-fatal; just means stale rows remain pending in DB
	}
	s.mcpPermissionHandler = &api.MCPPermissionHandler{Perm: s.permService, Q: s.queries}
	s.permissionHandler = &api.PermissionHandler{
		DB:    store.Wrap(db),
		Perm:  s.permService,
		Authz: authz,
	}
	s.pinnedMessageHandler = &api.PinnedMessageHandler{
		DB:    store.Wrap(db),
		Authz: authz,
	}

	// Ask-user service backs /mcp/ask-user-question and the chat-side REST
	// answer endpoints. Same 2h default timeout as PermissionService.
	s.askUserService = service.NewAskUserService(db, s.eventBus, s.notifyHub, 2*time.Hour)
	if err := s.askUserService.OnStartup(context.Background()); err != nil {
		slog.Warn("ask-user service: startup recovery failed", "err", err)
	}
	s.mcpAskUserHandler = &api.MCPAskUserHandler{Svc: s.askUserService, Q: s.queries}
	s.askUserHandler = &api.AskUserHandler{
		DB:    store.Wrap(db),
		Svc:   s.askUserService,
		Authz: authz,
	}

	// Initialize services
	s.projectSvc = service.NewProjectService(s.queries, db, s.notifyHub, authz)
	s.botSvc = service.NewBotService(s.queries, db, authz)
	s.botMemorySvc = service.NewBotMemoryService(s.queries, db)
	s.botMemoryAutoSvc = service.NewBotMemoryAutoCapture(s.botMemorySvc)
	s.botSvc.SetMemoryAuto(s.botMemoryAutoSvc)
	if s.cfg.AI.AnthropicAPIKey != "" || os.Getenv("ANTHROPIC_API_KEY") != "" || os.Getenv("NIUNIU_BOT_MEMORY_LLM_ENDPOINT") != "" {
		s.botMemorySvc.SetUpkeepLLM(service.NewAnthropicBotMemoryUpkeepLLM(s.cfg.AI.AnthropicAPIKey, "", ""))
	}
	s.botAssetSvc = service.NewBotAssetService(s.queries, db)
	s.botConnectorSvc = service.NewBotConnectorService(s.queries, db)
	s.botSkillSvc = service.NewBotSkillService(s.botAssetSvc)
	s.botPolicySvc = service.NewBotPolicyService(s.queries, db, s.botConnectorSvc, s.botAssetSvc, s.botSkillSvc)
	s.botPolicySvc.SetApprovalService(s.askUserService)
	s.botAutomationSvc = service.NewBotAutomationService(s.queries, db, s.botSvc)
	s.botAutomationSvc.SetMemoryAuto(s.botMemoryAutoSvc)
	s.botSvc.SetTaskUsageHook(func(ctx context.Context, taskID int64) {
		_ = s.botAutomationSvc.SyncTaskUsage(ctx, taskID)
	})
	s.botAutomationSvc.SetPolicyService(s.botPolicySvc)
	s.botAutomationSvc.SetEventBus(s.eventBus)
	s.botAutomationSvc.SetAssetService(s.botAssetSvc)
	s.botAutomationSvc.SetApprovalService(s.askUserService)
	s.botSafetySvc = service.NewBotSafetyService(s.queries, db, s.botSvc, s.botAssetSvc, s.botAutomationSvc)
	s.botObservabilitySvc = service.NewBotObservabilityService(s.queries, db)
	upkeepCtx, upkeepCancel := context.WithCancel(context.Background())
	s.botUpkeepCancel = upkeepCancel
	s.botMemorySvc.StartMemoryUpkeepScheduler(upkeepCtx, service.DefaultBotMemoryUpkeepInterval)
	s.botContextSvc = service.NewBotContextService(s.queries, s.botMemorySvc)
	s.botContextSvc.SetAssetResolver(s.botAssetSvc.ContextResolver())
	s.botContextSvc.SetObserveContextProvider(s.botSvc)
	// Automatic Bot memory extraction: observe agent turn outcomes on the shared
	// event bus so user corrections, task results and main-chat reflections are
	// captured without any manual API call.
	botMemoryCh := s.eventBus.Subscribe()
	go func() {
		for ev := range botMemoryCh {
			if ev.Type != event.EventAgentDone && ev.Type != event.EventAgentFailed {
				continue
			}
			if ev.SystemTurn {
				continue
			}
			if ev.WorkspaceId <= 0 {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			s.botMemoryAutoSvc.CaptureWorkspaceAgentOutcomeWithMessage(ctx, ev.WorkspaceId, ev.Type == event.EventAgentDone, ev.Content, ev.TurnUserMsgId)
			cancel()
		}
	}()
	s.botMemoryLayersSvc = service.NewBotMemoryLayersService(s.queries, db, s.botMemorySvc)
	s.repositorySvc = service.NewRepositoryService(s.queries, db, authz, s.cfg.DataDir)
	s.sessionSvc = service.NewSessionService(s.queries, db, &s.cfg.Workspace, s.cfg.DataDir, s.notifyHub, authz)
	s.botSvc.SetWorkspaceService(s.sessionSvc)
	s.botSvc.SetDataDir(s.cfg.DataDir)
	s.localRunnerSvc = service.NewLocalRunnerService(s.queries, store.Wrap(db), s.notifyHub)
	s.nodeSvc = service.NewNodeService(s.queries, store.Wrap(db))
	s.sessionSvc.SetPermissionService(s.permService)
	s.sessionSvc.SetAskUserService(s.askUserService)
	// Wire the event bus so archiving an incomplete Epic-child workspace emits a
	// workspace_completed{success:false} the execution engine can act on.
	s.sessionSvc.SetEventBus(s.eventBus)
	s.worktreeSvc = service.NewWorktreeService(s.queries, &s.cfg.Workspace)
	s.agentMgr = service.NewAgentManager(s.queries, &s.cfg.Agent)
	s.agentMgr.SetNotifyHub(s.notifyHub)
	s.agentMgr.SetMCPSessionService(s.mcpSessions)
	s.agentMgr.SetPermissionService(s.permService)
	s.agentMgr.SetAskUserService(s.askUserService)
	s.agentMgr.SetTerminalWorkspaceValidator(s.botSvc.ValidateTerminalWorkspace)
	// mcpWriter is wired after mcpGen is created below.
	s.reviewSvc = service.NewReviewService(s.queries)
	s.gitOpsSvc = service.NewGitOpsService(s.queries, s.notifyHub)
	s.gitOpsSvc.SetEventBus(s.eventBus)
	s.directorySvc = service.NewDirectoryService(s.cfg.DataDir)
	s.systemDepsSvc = service.NewSystemDepsService()
	// Pin the data dir: the in-app ffmpeg download installs under
	// <dataDir>/bin/ffmpeg/<goos>-<goarch>/ — exactly where the video module
	// resolves it (its --data-dir comes from the same cfg.DataDir). Without
	// this a custom data dir would download to one tree and look in another.
	s.systemDepsSvc.SetDataDir(s.cfg.DataDir)

	s.quickActionSvc = service.NewQuickActionService(s.queries, db, authz)
	// Seed the built-in studio quick actions under the user/0 sentinel
	// (issue #234). Idempotent (keyed on slug); failure is non-fatal.
	if err := s.quickActionSvc.SeedDefaults(context.Background()); err != nil {
		slog.Warn("seed quick actions failed", "error", err)
	}

	// Env preset service and handler — no more auto-seeded preset values.
	s.envPresetSvc = service.NewEnvPresetService(s.queries, db, authz)
	s.envPresetHandler = api.NewEnvPresetHandler(s.envPresetSvc)
	s.envPresetHandler.Authz = authz
	// One-shot AI helper subprocesses (goal suggest/classify, column-op suggest)
	// run outside any workspace; let them inherit the provider preset an owner
	// marked with service.OneShotProviderMarker. Resolved lazily per call.
	agentproxy.OneShotProviderEnvFunc = s.envPresetSvc.ResolveOneShotEnv
	s.envPresetHandler.DB = db

	// Env account + provider services. Seed defaults ONLY on the very first run
	// (fresh install with empty tables). Once seeded (or on an existing install
	// that already has data), mark done so user-deleted items never come back.
	s.envAccountSvc = service.NewEnvAccountService(s.queries, db, authz)
	s.envAccountHandler = api.NewEnvAccountHandler(s.envAccountSvc)
	s.envAccountHandler.Authz = authz
	s.envAccountHandler.DB = db

	s.envProviderSvc = service.NewEnvProviderService(s.queries, db, authz)
	s.envProviderHandler = api.NewEnvProviderHandler(s.envProviderSvc, s.envPresetSvc, s.envAccountSvc)
	s.envProviderHandler.Authz = authz
	s.envProviderHandler.DB = db

	// Capability backends (video-creation capability config). Separate from
	// env_providers on purpose: these bind the tool layer's generation
	// services and are projected as NN_CAP_* env into the capability module
	// process (plan docs/superpowers/plans/2026-09-27-video-creation-implementation.md §1).
	s.capabilityBackendSvc = service.NewCapabilityBackendService(s.queries, db)
	s.capabilityBackendHandler = api.NewCapabilityBackendHandler(s.capabilityBackendSvc)
	s.capabilityBackendHandler.Authz = authz

	if !store.HasEnvSeedRun(db) {
		existingProviders, _ := s.queries.ListEnvProviders(context.Background())
		existingAccounts, _ := s.queries.ListEnvAccounts(context.Background())
		if len(existingProviders) == 0 && len(existingAccounts) == 0 {
			// Truly fresh install — seed defaults for the first time.
			if err := s.envAccountSvc.SeedDefaults(context.Background()); err != nil {
				slog.Warn("seed env accounts failed", "error", err)
			}
			if err := s.envProviderSvc.SeedDefaults(context.Background()); err != nil {
				slog.Warn("seed env providers failed", "error", err)
			}
		}
		// Mark done regardless: existing installs (with data) skip seeding;
		// fresh installs just seeded. Either way, never re-seed again.
		store.MarkEnvSeedDone(db)
	}

	// Shared model library: seed the owner_id=0 builtin rows. Idempotent and
	// cheap, so it runs on every startup (not just fresh installs) to backfill
	// databases created before the model library existed.
	if err := service.SeedBuiltinModels(context.Background(), s.queries); err != nil {
		slog.Warn("seed builtin models failed", "error", err)
	}

	// Scene services (M1 — see docs/superpowers/specs/2026-05-17-scene-based-mcp-plugin-management-design.md).
	// Order: SceneService → SceneSeeder seeds builtins from embedded YAML →
	// PluginInstaller + SceneProjector wires depend on MCPConfigGenerator which is
	// initialized below (after agent manager) — projector/layer/matcher set after
	// mcpGenerator. SceneHandler can be constructed eagerly because it only depends
	// on SceneService + Authz.
	s.sceneSvc = service.NewSceneService(db)
	s.sceneSeeder = service.NewSceneSeeder(s.queries)
	if err := s.sceneSeeder.Run(context.Background()); err != nil {
		slog.Warn("seed builtin scenes failed", "error", err)
	}
	s.sceneHandler = api.NewSceneHandler(s.sceneSvc, authz)
	s.projectSceneHandler = api.NewProjectSceneHandler(s.queries, authz)
	s.projectSceneSvc = service.NewProjectSceneService(db)

	// Per-user git authorship (Phase 0):
	// docs/superpowers/specs/2026-05-19-per-user-git-identity-design.md
	// The service resolves users.{display_name,email,username} so PTY spawns
	// can inject GIT_AUTHOR_*/GIT_COMMITTER_* into the Claude CLI subprocess.
	s.gitIdentitySvc = service.NewGitIdentityService(db)
	s.agentMgr.SetGitIdentityService(s.gitIdentitySvc)
	// Server-initiated commits (workspace "commit" button, complete-workspace,
	// repository commit-all) must carry the acting user's signature too, not
	// just agent subprocess commits.
	s.gitOpsSvc.WithGitIdentity(s.gitIdentitySvc)
	s.repositorySvc.SetGitIdentityService(s.gitIdentitySvc)
	s.gitIdentityHandler = api.NewGitIdentityHandler(s.gitIdentitySvc)

	// Server settings (admin-tunable global K/V). Backs the admin settings
	// endpoint and the runtime-tunable orchestration cost guardrails.
	s.serverSettingsSvc = service.NewServerSettingsService(store.Wrap(db))

	// License gate. Personal edition (auth disabled) uses a no-op Gate; the team
	// edition (auth enabled) wires the real seat/license Service. The Gate
	// interface is the seam that lets the real implementation live outside the
	// open-source core (enterprise build injects it via the same interface).
	licensePath := filepath.Join(cfg.DataDir, "license.lic")
	licenseDB := store.Wrap(db)
	if cfg.Auth.Enabled && license.Factory != nil {
		s.licenseSvc = license.Factory(license.FactoryOpts{DB: licenseDB, Path: licensePath})
		s.licenseSvc.SetSeatCounter(func(ctx context.Context) (int64, error) {
			var n int64
			err := licenseDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
			return n, err
		})
		s.licenseSvc.SetEnforced(cfg.Auth.Enabled)
		if err := s.licenseSvc.Load(context.Background()); err != nil {
			slog.Warn("license: load failed, continuing", "error", err)
		}
		s.licenseSvc.StartTicker(context.Background())
	} else {
		s.licenseSvc = license.NopGate{}
	}

	// Consent gate: per-user acceptance of the privacy & disclaimer agreement.
	// Self-contained over the same wrapped DB; the agreement TEXT lives in the
	// SPA i18n bundle, the server only tracks versions. Always enforced (the
	// disclaimer matters for every edition, including single-user personal).
	s.consentSvc = consent.NewService(store.Wrap(db))

	// AgentProxy (initialized before handlers that depend on it)
	s.agentProxy = agentproxy.NewAgentProxy(s.queries, s.cfg)
	s.botAutomationSvc.SetMainChatDeliverer(s.agentProxy)
	s.botSvc.SetMessageDeliverer(s.agentProxy)
	// Stopping a Bot task cancels its live agent session (agentproxy Stop) and
	// releases any pending permission / ask-user prompts for that workspace.
	// Wired here as a callback so service does not depend on agentproxy.
	s.botSvc.SetWorkspaceSessionStopper(func(ctx context.Context, workspaceID int64) error {
		if s.agentProxy != nil {
			if sess := s.agentProxy.GetSession(workspaceID); sess != nil {
				if err := sess.Stop(ctx); err != nil {
					return err
				}
			}
		}
		if s.nodeExecSvc != nil && s.nodeExecSvc.HandlesWorkspace(ctx, workspaceID) {
			if err := s.nodeExecSvc.Stop(ctx, workspaceID); err != nil {
				return err
			}
		}
		if s.agentMgr != nil {
			_ = s.agentMgr.StopTerminal(ctx, workspaceID)
		}
		if s.permService != nil {
			_ = s.permService.CancelByWorkspace(ctx, workspaceID, "session_end")
		}
		if s.askUserService != nil {
			_ = s.askUserService.CancelByWorkspace(ctx, workspaceID, "session_end")
		}
		return nil
	})
	s.agentProxy.SetWorkspaceProvenanceRecorder(s.botAssetSvc)
	s.agentProxy.SetServerSettings(s.serverSettingsSvc)
	// Probe claude CLI availability in a goroutine so a slow / hanging CLI never
	// blocks server startup; the result feeds ClaudeCLIAvailable(), which gates
	// the one-shot suggestion/generation helpers (goal_condition / column_op /
	// prompt-gen) and the /health probe.
	go agentproxy.ProbeClaudeCLI(context.Background())
	// Point the one-shot helpers at the SAME niuniu-agent the interactive
	// paths use (config command, else sidecar/install discovery - never a
	// bare PATH lookup that misses the desktop sidecar directory).
	agentproxy.SetNiuniuAgentConfiguredCommand(s.cfg.Agent.NiuniuAgentCli.Command)
	go agentproxy.ProbeNiuniuAgentCLI()
	s.agentProxy.SetStatusHook(s.agentMgr) // wire workspace status transitions
	s.agentProxy.SetMCPSessionService(s.mcpSessions)
	// Codex approval bridge (B2): route `approval/request` notifications
	// through the same PermissionService used by Claude's MCP tool path.
	s.agentProxy.SetPermissionGate(&service.PermissionAgentProxyAdapter{Svc: s.permService})
	// Per-user git authorship for the agentproxy chat path (Phase 0).
	// GitIdentityService implicitly satisfies agentproxy.GitIdentityResolver
	// because both declare ResolveNameEmail with the same signature.
	s.agentProxy.SetGitIdentityResolver(s.gitIdentitySvc)
	mcpGen := service.NewMCPConfigGenerator(cfg)
	s.mcpRegistry = service.NewClaudeMCPRegistry()
	s.mcpDetector = service.NewWorkspaceMCPDetector(s.mcpRegistry)
	mcpGen.SetRegistry(s.mcpRegistry)
	s.agentProxy.SetMCPWriter(service.NewAgentProxyMCPWriter(mcpGen))
	s.agentMgr.SetMCPWriter(mcpGen)
	s.sessionSvc.SetMCPGenerator(mcpGen)
	mcpGen.SetLocalRunner(s.localRunnerSvc) // conditional local-runner tool-group injection (#526 子B)
	// NN_CAP_* env for scene-declared capability modules (video-gen) projected
	// into .mcp.json (video-creation plan §3; capability service built above).
	mcpGen.SetCapabilityEnv(service.NewCapabilityBackendEnvResolver(s.queries, s.capabilityBackendSvc))
	// Capability-module availability probe: ListModules reports whether each
	// module's runtime binary (niuniu-video-mcp) is present on this host.
	s.capabilityBackendHandler.ModuleBinaryFinder = mcpGen
	s.mcpGenerator = mcpGen

	// Scene projector + layer service + matcher + plugin installer. These
	// depend on the MCPConfigGenerator + NotificationHub, so they're wired
	// after mcpGen is set on the struct above.
	s.pluginInstaller = service.NewPluginInstaller("")
	s.marketplaceManager = service.NewMarketplaceManager("")
	s.sceneProjector = service.NewSceneProjector(
		db,
		cfg.DataDir,
		s.mcpGenerator,
		s.pluginInstaller,
		s.notifyHub,
		// extCred is wired below once ExternalCredentialService is constructed
		// (it depends on the keyring, built later in New). The projector tolerates
		// a nil here and is back-filled via SetExternalCredentialService.
		nil,
	)
	s.sceneLayerSvc = service.NewSceneLayerService(db, s.sceneProjector)
	s.sceneMatcher = service.NewSceneMatcher(db, cfg.DataDir)
	s.workspaceSceneHandler = api.NewWorkspaceSceneHandler(
		s.sceneLayerSvc, s.sceneProjector, s.sceneMatcher, authz, s.queries,
	)
	s.pluginInstallHandler = api.NewPluginInstallHandler(
		s.pluginInstaller, s.marketplaceManager, authz, s.queries, cfg.Auth.Enabled,
	)
	// Cross-agent skill management console (issue #666, SkillsGate-style).
	s.skillManager = service.NewSkillManager(db, cfg.DataDir, s.pluginInstaller)
	s.skillsHandler = api.NewSkillsHandler(s.skillManager, authz)
	// Plumb layer service + projector into SessionService so the create path
	// can install the empty base layer + prefill any project-default scenes.
	s.sessionSvc.SetSceneLayerService(s.sceneLayerSvc)
	s.sessionSvc.SetSceneProjector(s.sceneProjector)
	s.botSvc.SetSceneLayerService(s.sceneLayerSvc)
	s.sceneProjector.SetLocalRunner(s.localRunnerSvc) // claude.md prompt-fragment injection (#526 子B)
	// #526: when a desktop runner connects/disconnects, regenerate that
	// workspace's .mcp.json so the local-runner tool group matches presence on
	// the NEXT agent launch (MCP config is a session-start snapshot — this fixes
	// "runner came online after the session started, tools stayed disabled").
	s.localRunnerSvc.SetReproject(func(ctx context.Context, wsID int64) {
		if _, err := s.sceneProjector.Apply(ctx, wsID); err != nil {
			slog.Warn("local-runner: scene reprojection failed", "workspace", wsID, "error", err)
		}
	})

	// Cross-node execution (task #148): dispatches Bot tasks/main sessions to
	// owner/org execution nodes, forwards node events into the control-plane
	// message store + SSE hub, and wires offline/removal semantics.
	s.nodeExecSvc = service.NewNodeExecutionService(s.queries, store.Wrap(db))
	s.nodeExecSvc.SetNodeTransport(s.nodeSvc)
	s.nodeExecSvc.SetHub(s.agentProxy.GetHub())
	s.nodeExecSvc.SetEventBus(s.eventBus)
	s.nodeExecSvc.SetStatusHook(s.agentMgr)
	s.nodeExecSvc.SetMCPSessionService(s.mcpSessions)
	s.nodeExecSvc.SetSceneProjector(s.sceneProjector)
	s.nodeExecSvc.SetBotService(s.botSvc)
	s.nodeExecSvc.SetSessionService(s.sessionSvc)
	s.nodeExecSvc.SetDataDir(s.cfg.DataDir)
	s.botSvc.SetNodeExecutionService(s.nodeExecSvc)
	s.agentProxy.SetRemoteExecution(s.nodeExecSvc)
	s.nodeSvc.SetFrameHandler(func(nodeID int64, typ string, payload json.RawMessage) {
		fctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.nodeExecSvc.HandleNodeFrame(fctx, nodeID, typ, payload)
	})
	s.nodeSvc.SetConnectionHooks(
		func(ctx context.Context, nodeID int64) { s.nodeExecSvc.OnNodeConnected(ctx, nodeID) },
		func(ctx context.Context, nodeID int64) { s.nodeExecSvc.OnNodeDisconnected(ctx, nodeID) },
	)
	s.nodeSvc.SetRemoveHook(func(ctx context.Context, n *store.Node) { s.nodeExecSvc.OnNodeRemoved(ctx, n) })

	// Initialize handlers
	s.projectHandler = api.NewProjectHandler(s.projectSvc, s.projectSceneSvc, authz)
	s.projectHandler.DB = db
	s.botHandler = api.NewBotHandler(s.botSvc, authz)
	s.botHandler.DB = db
	botGroupSvc := service.NewBotGroupService(s.queries, db, authz)
	botGroupSvc.SetBotService(s.botSvc)
	botGroupSvc.SetMessageDeliverer(s.agentProxy)
	s.botGroupHandler = api.NewBotGroupHandler(botGroupSvc, authz)
	s.botGroupHandler.DB = db
	s.botHandler.Groups = botGroupSvc
	s.botHandler.Proxy = s.agentProxy
	s.botHandler.Memories = s.botMemorySvc
	s.botHandler.Context = s.botContextSvc
	s.botHandler.MemoryAuto = s.botMemoryAutoSvc
	s.botHandler.Layers = s.botMemoryLayersSvc
	s.botHandler.Hub = service.NewBotMemoryHubService(s.queries, db, s.botMemorySvc, s.cfg.DataDir)
	s.botHandler.Assets = s.botAssetSvc
	s.botHandler.Automations = s.botAutomationSvc
	s.botHandler.Connectors = s.botConnectorSvc
	s.botHandler.Skills = s.botSkillSvc
	s.botHandler.Policy = s.botPolicySvc
	s.botHandler.Observability = s.botObservabilitySvc
	s.botHandler.Safety = s.botSafetySvc
	s.repositoryHandler = api.NewRepositoryHandler(s.repositorySvc)
	s.repositoryHandler.Authz = authz
	s.repositoryHandler.DB = db
	// Managed-task handler (定时任务): backs the create_managed_task MCP tool —
	// provisions a recurring no-repo session + cron schedule over the session
	// services.
	s.managedTaskHandler = api.NewManagedTaskHandler(s.sessionSvc, s.projectSvc, authz, s.queries, s.projectSceneSvc)

	s.sessionHandler = api.NewSessionHandler(s.sessionSvc)
	s.sessionHandler.Bots = s.botSvc
	s.tokenUsageHandler = &api.TokenUsageHandler{
		Svc:   service.NewTokenUsageService(s.queries),
		Authz: authz,
		DB:    db,
	}
	s.providerUsageHandler = &api.ProviderUsageHandler{
		Svc:   service.NewProviderUsageService(s.queries),
		Authz: authz,
		DB:    db,
	}
	s.sessionHandler.Proxy = s.agentProxy
	s.sessionHandler.AgentMgr = s.agentMgr
	s.sessionHandler.Q = s.queries
	s.sessionHandler.DB = db
	s.sessionHandler.Authz = authz
	s.sessionHandler.RepoSvc = s.repositorySvc
	s.sessionHandler.Perm = s.permService
	s.sessionMCPHandler = api.NewSessionMCPHandler(
		s.sessionSvc,
		s.mcpRegistry, s.mcpDetector,
		authz,
	)
	s.localRunnerHandler = api.NewLocalRunnerHandler(s.localRunnerSvc, authz)
	s.nodeHandler = api.NewNodeHandler(s.nodeSvc, authz)
	s.nodeHandler.DB = db
	s.nodeHandler.Bots = s.botSvc
	s.nodeGateway = nodegateway.New(nodegateway.Options{DataDir: cfg.DataDir, Version: api.Version})
	s.nodeJoinMgr = nodejoin.NewManager(nodejoin.Options{DataDir: cfg.DataDir, Version: api.Version})
	s.nodeJoinHandler = api.NewNodeJoinHandler(s.nodeJoinMgr)
	s.nodeGatewayHandler = api.NewNodeGatewayHandler(s)
	// Inbox service backs the /mcp/inbox/{send,read} endpoints. Writes per-
	// recipient JSON under <DataDir>/inbox/<workspace_id>/ — the on-disk shape
	// matches what the legacy niuniu-mcp inbox_* tools produced, so migrating
	// between the two is non-breaking.
	inboxRoot := filepath.Join(cfg.DataDir, "inbox")
	inboxSvc := service.NewInboxService(inboxRoot, s.queries, s.eventBus)
	s.teamHandler = &api.TeamHandler{Q: s.queries, WorkspaceSvc: s.sessionSvc, EventBus: s.eventBus, InboxSvc: inboxSvc, Authz: authz}
	// Cross-workspace agent messaging (same-project scope). Delivery reuses
	// the agent proxy's normal message path, so an inbound message queues,
	// starts an idle workspace and shows up in its chat like any other.
	s.sessionMessageSvc = service.NewSessionMessageService(s.queries, s.agentProxy)
	s.sessionMessageHandler = &api.SessionMessageHandler{Svc: s.sessionMessageSvc}

	// Hourly MCP session-token maintenance. A workspace can live for weeks with
	// idle 停留 gaps between activity; the fixed TTL alone would let its token
	// expire mid-life and 401 every /mcp call. So each tick FIRST renews tokens
	// for every workspace with a live agent (PTY process or proxy session) — the
	// in-memory maps are the authoritative liveness signal, since a proxy session
	// stays alive across per-turn subprocess spawns that flip agent_status to
	// "idle". A clean Stop revokes the token, so a stopped workspace drops out of
	// renewal and its token then lapses. THEN cleanup deletes rows that have truly
	// expired (stopped/crashed sessions), preventing unbounded growth. Renew
	// before cleanup so a live token is never briefly deletable.
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		renewActive := func() {
			ctx := context.Background()
			seen := make(map[int64]bool)
			renew := func(ids []int64) {
				for _, wsID := range ids {
					if seen[wsID] {
						continue
					}
					seen[wsID] = true
					if err := s.mcpSessions.RenewForWorkspace(ctx, wsID); err != nil {
						slog.Warn("mcp session heartbeat renew failed", "workspaceID", wsID, "err", err)
					}
				}
			}
			if s.agentMgr != nil {
				renew(s.agentMgr.LiveWorkspaceIDs())
			}
			if s.agentProxy != nil {
				renew(s.agentProxy.LiveWorkspaceIDs())
			}
		}
		for range ticker.C {
			renewActive()
			if err := s.mcpSessions.CleanupExpired(context.Background()); err != nil {
				slog.Warn("mcp session cleanup failed", "err", err)
			}
		}
	}()

	// Daily maintenance: prune token-usage hourly buckets older than one year,
	// and sweep any orphaned messages/schedules left by deleted workspaces.
	// Runs once immediately on boot, then every 24h. A recover keeps a stray
	// panic from permanently killing the prune loop.
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		prune := func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("daily maintenance panicked", "recover", r)
				}
			}()
			ctx := context.Background()
			cutoff := time.Now().UTC().Add(-365 * 24 * time.Hour)
			if err := s.queries.PruneSessionSessionTokenHourly(ctx, cutoff); err != nil {
				slog.Warn("token hourly prune failed", "err", err)
			}
			// Subscription-platform history keeps THREE months (vs a year for the
			// workspace series): it exists to compare current platform spend and
			// throttling, and the per-provider x per-hour grain makes it the
			// widest of these tables.
			providerCutoff := time.Now().UTC().Add(-providerUsageRetention)
			if err := s.queries.PruneProviderTokenHourly(ctx, providerCutoff); err != nil {
				slog.Warn("provider token hourly prune failed", "err", err)
			}
			if err := s.queries.PruneProviderRateLimitEvents(ctx, providerCutoff); err != nil {
				slog.Warn("provider rate-limit events prune failed", "err", err)
			}
			if err := s.queries.PruneOrphanedSessionMessages(ctx); err != nil {
				slog.Warn("orphaned agent_messages prune failed", "err", err)
			}
			if err := s.queries.PruneOrphanedSessionSessionSessionSchedules(ctx); err != nil {
				slog.Warn("orphaned workspace_schedules prune failed", "err", err)
			}
			// IM-bot onboarding tokens are single-use and expire in 15 minutes, but
			// nothing ever deleted the spent/expired rows — the query existed and was
			// generated, with zero callers, so the table grew forever (found while
			// fixing issue #681). Safe to run unconditionally: it only removes rows
			// already past their expiry, which can no longer be redeemed.
			if err := s.queries.DeleteExpiredOnboardingTokens(ctx); err != nil {
				slog.Warn("expired imbot onboarding tokens prune failed", "err", err)
			}
			// Same contract for the generic credential-onboarding tokens
			// (issue #727) — single-use, 15-minute TTL, so spent/expired rows
			// have no reason to persist.
			if err := s.queries.DeleteExpiredCredentialOnboardingTokens(ctx); err != nil {
				slog.Warn("expired credential onboarding tokens prune failed", "err", err)
			}
		}
		for {
			prune()
			<-ticker.C
		}
	}()

	// SQLite-only: WAL checkpoint + VACUUM (runs without stopping the server).
	// Starts 10 minutes after boot to avoid startup contention.
	if store.Driver == "sqlite" {
		go runSQLiteMaintenance(context.Background(), db, s.queries, s.cfg.Storage.SQLite.AgentMessageRetentionDays)
	}

	// Anonymous personal-edition telemetry (Epic #329 / #365): one delayed open
	// ping then a 24h keep-alive heartbeat. Only runs on Auth.Enabled=false
	// (personal / self-hosted single-user); nil on vendor-hosted team edition.
	// Each tick it reads a live opt-out mirror flipped by the #366 /api/config
	// setter (wired below). Best-effort, never blocks boot.
	s.telemetryReporter = telemetry.MaybeStart(context.Background(), cfg, api.Version)

	// Unified white-box memory (#256): session extraction + the project-memory
	// context file are memory operations; there is no separate learnings layer.
	s.memorySvc = service.NewMemoryService(s.queries, db, s.cfg.Agent.ClaudeCode.Command)
	// Inject the bound Claude account's CLAUDE_CONFIG_DIR (and workspace env)
	// into the extraction subprocess so it authenticates like the agent session;
	// otherwise a bare `claude -p` fails with "exit status 1" when credentials
	// live in a niuniu-managed config dir rather than ~/.claude.
	s.memoryHandler = api.NewMemoryHandler(s.memorySvc, authz, db, s.notifyHub)
	// Unified memory layer: one write entry, cross-store scope retrieval,
	// promotion/demotion, native sync and observability.
	s.unifiedMemorySvc = service.NewUnifiedMemoryService(s.queries, db, s.botMemorySvc, s.memorySvc)
	s.botContextSvc.SetUnifiedMemoryService(s.unifiedMemorySvc)
	s.botHandler.Unified = s.unifiedMemorySvc
	s.memoryHandler.WithUnifiedMemory(s.unifiedMemorySvc)
	s.agentProxy.SetNativeMemorySyncer(s.unifiedMemorySvc)
	// Spill cache for oversized MCP tool results (context-window protection).
	s.spillSvc = service.NewSpillService(s.cfg.DataDir)
	s.spillHandler = api.NewSpillHandler(s.spillSvc)
	s.agentProxy.SetMemoryFileWriter(s.memorySvc)

	// Session auto-cleanup: an hourly sweeper runs (a) the global expiry pass
	// for every session idle past the server setting workspace.expire_days
	// (0 = off) and (b) per-project policies that delete completed / not-started
	// sessions idle past the project's retention window (projects.cleanup_enabled,
	// OFF by default).
	s.cleanupSvc = service.NewSessionCleanupService(s.queries, db, s.sessionSvc, s.serverSettingsSvc)
	s.cleanupHandler = api.NewSessionCleanupHandler(s.cleanupSvc, authz)
	s.worktreeHandler = api.NewWorktreeHandler(s.worktreeSvc)
	s.agentHandler = api.NewAgentHandler(s.agentMgr, s.sessionSvc)
	s.agentHandler.Authz = authz
	s.agentHandler.BotSvc = s.botSvc
	s.agentHandler.NodeExec = s.nodeExecSvc
	// Route review comments through the agentproxy chat session (not the PTY
	// AgentManager, which is idle during proxy-based chat) so "send to agent"
	// works while reviewing in focus mode.
	s.reviewSvc.SetAgentProxy(service.NewProxyShim(s.agentProxy))
	s.reviewHandler = api.NewReviewHandler(s.reviewSvc, s.sessionSvc)
	s.reviewHandler.Authz = authz
	s.gitOpsHandler = api.NewGitOpsHandler(s.gitOpsSvc)
	s.gitOpsHandler.Authz = authz
	s.directoryHandler = api.NewDirectoryHandler(s.directorySvc)
	s.systemDepsHandler = api.NewSystemDepsHandler(s.systemDepsSvc, !s.cfg.Auth.Enabled)
	// Local-directory browser for the knowledge-base folder picker —
	// personal edition only (server runs on the user's own machine).
	s.fsHandler = api.NewFSHandler(!s.cfg.Auth.Enabled)
	s.agentProxyHandler = api.NewAgentProxyHandler(s.agentProxy, s.sessionSvc)
	s.agentProxyHandler.Authz = authz
	s.agentProxyHandler.BotSvc = s.botSvc
	s.quickActionHandler = api.NewQuickActionHandler(s.quickActionSvc)
	s.quickActionHandler.Authz = authz
	s.quickActionHandler.DB = db

	// Autohost 安全网: hidden-ref checkpoint service (refs/niuniu/<ws>/<issue>/<step>).
	// Backs the session-finalize snapshot and the timeline/diff/revert query
	// surface. See service/checkpoint.go.
	s.checkpointSvc = service.NewCheckpointService(store.Wrap(db), s.queries)

	// Workspace operations service and handler
	sessionOpsSvc := service.NewSessionOpsService(s.queries, s.sessionSvc, s.eventBus)
	sessionOpsSvc.SetCheckpointService(s.checkpointSvc)
	sessionOpsSvc.SetGitIdentityService(s.gitIdentitySvc)
	// Completed workspaces addressed by a peer agent are restarted in place
	// (same workspace finishes its own work) rather than rejected.
	s.sessionMessageSvc.SetReopener(sessionOpsSvc)
	s.sessionOpsHandler = api.NewSessionOpsHandler(sessionOpsSvc, s.sessionSvc)
	s.sessionOpsHandler.Authz = authz

	// Autohost 安全网: checkpoint timeline / diff / revert handler (REST + MCP).
	s.checkpointHandler = api.NewCheckpointHandler(s.checkpointSvc, s.queries)
	s.checkpointHandler.Authz = authz
	// 视频创作 P3: video-product thin API over <ws>/video-project/ (plan §4).
	// Dispatch reuses the epic engine's RequestChanges service path, so the
	// engine must already be wired (it is, above).
	videoProjectSvc := service.NewVideoProjectService(s.queries, s.cfg.DataDir)
	s.videoProjectHandler = api.NewVideoProjectHandler(videoProjectSvc)
	s.videoProjectHandler.Authz = authz
	// Slash command service and handler
	slashCommandSvc := service.NewSlashCommandService(&s.cfg.Agent)
	s.slashCommandHandler = api.NewSlashCommandHandler(slashCommandSvc, authz)

	// Claude usage service and handler. JSONL-aggregation backend, no
	// Anthropic API calls. See spec docs/superpowers/specs/2026-05-02-claude-usage-jsonl-aggregation-design.md.
	claudeUsageSvc := service.NewClaudeUsageService(s.cfg.Auth.Enabled)
	// Forward Claude CLI rate_limit_event observations from the agent stream
	// into the usage panel so it can show the authoritative 5h-window reset
	// time (only obtainable via this passive path; /api/oauth/usage is blocked).
	s.agentProxy.SetUsageRecorder(claudeUsageSvc)

	// Monthly model-token budgets: the owner cap is a hard stop enforced in
	// AgentProxy (new sessions/turns); project caps only emit a warning.
	s.modelBudgetSvc = service.NewModelBudgetService(s.queries, s.notifyHub)
	s.agentProxy.SetModelBudgetChecker(s.modelBudgetSvc)
	// Bot asset self-evolution eval uses the real one-shot model path and the
	// same monthly model budget gate; static/skill/workflow cases stay local.
	s.botAssetSvc.SetEvalModelRunner(service.NewOneShotBotAssetModelRunner(s.queries))
	s.botAssetSvc.SetEvalBudgetGate(service.NewModelBudgetBotAssetEvalGate(s.modelBudgetSvc))

	// Shared model library + usage/budget API (design §11.1).
	modelLibrarySvc := service.NewModelLibraryService(s.queries)
	s.modelHandler = api.NewModelHandler(
		modelLibrarySvc,
		service.NewModelRefreshService(s.queries, modelLibrarySvc),
		service.NewModelUsageService(s.queries),
		s.modelBudgetSvc,
	)
	s.modelHandler.Authz = authz

	// Session-state recorder: snapshots workspace git state on idle and
	// reports drift on the next --resume. See P1.1 design notes.
	s.agentProxy.SetSessionStateRecorder(service.NewSessionStateService(s.queries))

	// Agent file service
	s.agentFileSvc = service.NewAgentService(s.queries, s.cfg, authz)
	s.agentFileSvc.EnsureAgentDir()
	if err := s.agentFileSvc.MigrateAgentLayout(context.Background()); err != nil {
		slog.Warn("migrate agent layout failed", "error", err)
	}
	if err := s.agentFileSvc.SeedDefaultAgents(context.Background()); err != nil {
		slog.Warn("seed default agents failed", "error", err)
	}
	s.agentFileHandler = api.NewAgentFileHandler(s.agentFileSvc)
	s.agentFileHandler.Authz = authz

	// Prompt generation service and handler
	anthropicKey := cfg.AI.AnthropicAPIKey
	if anthropicKey == "" {
		anthropicKey = os.Getenv("ANTHROPIC_API_KEY")
	}
	promptGenSvc := service.NewPromptGenService(anthropicKey)
	s.promptGenHandler = &api.PromptGenHandler{Svc: promptGenSvc}

	// Agent Registry
	localSource := registry.NewCLISource(cfg.Agent.ClaudeCode.Command)
	communitySource := registry.NewCommunitySource("community-default", "", false)
	if len(cfg.AgentRegistry.Registries) > 0 {
		r := cfg.AgentRegistry.Registries[0]
		communitySource = registry.NewCommunitySource(r.Name, r.URL, r.Enabled)
	}
	customSource := registry.NewCustomSource(cfg.AgentRegistry.CustomAgentsDir)
	curatedSource := registry.NewCuratedSource()
	s.agentRegistry = registry.NewAgentRegistry(localSource, communitySource, customSource, curatedSource)
	s.agentRegistryHandler = api.NewAgentRegistryHandler(s.agentRegistry)

	// Workspace task handler
	s.sessionTaskHandler = &api.SessionTaskHandler{
		Q:     s.queries,
		Proxy: s.agentProxy,
	}

	// Auth service and handler
	authSecret := config.GetAuthSecret()
	s.authSecret = authSecret
	authSvc := service.NewAuthService(s.queries, s.db, authSecret, cfg.Auth.TokenExpiry, cfg.Auth.RefreshExpiry)
	s.authHandler = api.NewAuthHandler(authSvc)
	s.mfaHandler = api.NewMFAHandler(authSvc)

	// Background GC: trim login_attempts older than 90d once per 24h.
	// Uses context.Background() per the project convention (see scheduler /
	// gateRunner). Disabled when Auth.Enabled=false because personal mode
	// produces no meaningful audit traffic.
	if cfg.Auth.Enabled {
		authSvc.Audit().StartGC(context.Background(), 90*24*time.Hour, 24*time.Hour)
		// MFA keyring: separate key file so it can be rotated independently
		// from the integration-secret key. Auto-generates on first boot.
		// MFA keyring: separate file so it can be rotated independently.
		// Auto-generated on first boot. Failure is non-fatal (team stays up
		// without MFA) and logged at ERROR level so ops notices.
		if mfaKeyring, err := crypto.LoadOrCreate(filepath.Join(cfg.DataDir, "auth_mfa_key")); err != nil {
			slog.Error("mfa keyring unavailable — MFA disabled", "error", err)
		} else {
			authSvc.MFA = service.NewMFAService(s.queries, mfaKeyring)
		}
	}

	// Mandatory two-factor enrollment policy. `available` is gated on
	// authSvc.MFA being non-nil: if the keyring failed above, nobody CAN enroll,
	// so enforcing would lock every member out of a running deployment. Warn
	// loudly in that case since the configured security policy is silently
	// inactive.
	mfaAvailable := authSvc.MFA != nil
	if cfg.Auth.Enabled && cfg.Auth.MFA.Enforce && !mfaAvailable {
		slog.Error("auth.mfa.enforce is on but the MFA subsystem is unavailable — mandatory enrollment is NOT being enforced",
			"fix", "resolve the auth_mfa_key error above")
	}
	s.mfaPolicySvc = mfapolicy.NewService(
		s.queries,
		cfg.Auth.Enabled,
		cfg.Auth.MFA.Enforce,
		mfaAvailable,
		cfg.Auth.MFA.RequiredRoles,
	)
	s.mfaHandler.SetPolicy(s.mfaPolicySvc)
	if s.mfaPolicySvc.Active() {
		slog.Info("mandatory two-factor enrollment is enforced",
			"required_roles", cfg.Auth.MFA.RequiredRoles)
	}

	// Refuse to boot a network-auth-enabled server that still ships the built-in
	// default admin credential (username "niuniu" / password "niuniu123"). It is
	// public knowledge, so any exposed instance would be one login away from full
	// admin takeover. Operators set real credentials in config.yaml; local/demo
	// runs that intentionally want the default can set NIUNIU_ALLOW_DEFAULT_ADMIN=1.
	if cfg.Auth.Enabled && os.Getenv("NIUNIU_ALLOW_DEFAULT_ADMIN") == "" {
		for _, u := range cfg.Auth.Users {
			if u.Password == defaultAdminPassword {
				slog.Error("refusing to start: built-in default admin password is still in effect",
					"username", u.Username,
					"fix", "set a real password in config.yaml (auth.users), or export NIUNIU_ALLOW_DEFAULT_ADMIN=1 for local/demo use")
				os.Exit(1)
			}
		}
	}

	// Seed configured users from config.yaml
	if len(cfg.Auth.Users) > 0 {
		type seedUser = struct{ Username, Password, DisplayName, Role string }
		seeds := make([]seedUser, len(cfg.Auth.Users))
		for i, u := range cfg.Auth.Users {
			seeds[i] = seedUser{u.Username, u.Password, u.DisplayName, u.Role}
		}
		if err := authSvc.SeedUsers(context.Background(), seeds); err != nil {
			slog.Warn("seed auth users failed", "error", err)
		}
	}

	// Attachment handler
	s.attachmentHandler = api.NewAttachmentHandler(s.queries, s.sessionSvc)
	s.attachmentHandler.Authz = authz
	s.attachmentHandler.SetImageOpts(cfg.ImageOptimization.Enabled, imageopt.Options{
		TriggerLongEdgePx: cfg.ImageOptimization.TriggerLongEdgePx,
		TriggerSizeBytes:  cfg.ImageOptimization.TriggerSizeBytes,
		TargetLongEdgePx:  cfg.ImageOptimization.TargetLongEdgePx,
		TargetMaxBytes:    cfg.ImageOptimization.TargetMaxBytes,
		MinQuality:        cfg.ImageOptimization.MinQuality,
		MinLongEdgePx:     cfg.ImageOptimization.MinLongEdgePx,
	})

	// File tree handler
	s.fileTreeHandler = api.NewFileTreeHandler(s.queries)
	s.fileTreeHandler.Authz = authz

	s.sessionSvc.SetRepositoryService(s.repositorySvc)
	s.sessionSvc.SetAgentProxy(s.agentProxy)

	// Automatic project-memory maintenance: an hourly scheduler runs, per project
	// whose schedule is due, a maintenance session whose agent fixes the memory
	// library via niuniu-mcp. OFF by default (empty projects.memory_sweep_cron).
	s.memoryMaintBoard = service.NewMemoryMaintBoard(s.sessionSvc, s.queries, s.agentProxy)
	s.memorySvc.StartMemoryMaintenanceScheduler(context.Background(), s.memoryMaintBoard)
	s.memoryHandler.WithMaintBoard(s.memoryMaintBoard) // enables the manual "run once" trigger

	// Start the per-project workspace auto-cleanup sweeper (see construction above).
	s.cleanupSvc.StartCleanupScheduler(context.Background())
	// Health handler
	s.healthHandler = api.NewHealthHandler(cfg.Server.ID, cfg.Auth.Enabled)

	// App-update handler — proxies the latest desktop release from the official
	// website changelog (api.github.com is 403-blocked from mainland China).
	s.appUpdateHandler = api.NewAppUpdateHandler("")

	// Config handler (GET/PUT /api/config). Owns the live cfg + config.Save.
	s.configHandler = api.NewConfigHandler(cfg)
	// Back the read-only capability flags in the /config snapshot with the
	// admin-settings store.
	s.configHandler.Settings = s.serverSettingsSvc
	// Wire the telemetry opt-out toggle to the running reporter so flipping it in
	// Settings stops/resumes reporting immediately (next tick) without a restart
	// (#366 -> #365). nil reporter (team edition) leaves the toggle persist-only.
	if s.telemetryReporter != nil {
		s.configHandler.OnTelemetryToggle = s.telemetryReporter.SetEnabled
	}

	// Admin settings handler (Phase 2). Exposes the whitelisted admin-tunable
	// server settings keys (orchestration guardrails, etc.).
	s.adminSettingsHandler = api.NewAdminSettingsHandler(s.serverSettingsSvc)
	s.licenseHandler = api.NewLicenseHandler(s.licenseSvc)
	s.consentHandler = api.NewConsentHandler(s.consentSvc)

	// 工作空间分享（团队版 feature；个人版被 NopGate 关死）。unlock cookie 的
	// HMAC 密钥从 authSecret 派生（server 级已有随机源，无需另存）。
	secret := sha256.Sum256([]byte("niuniu-share-unlock:" + authSecret))
	s.workspaceShareSvc = service.NewSessionShareService(s.queries, s.serverSettingsSvc, secret[:])
	s.sessionShareHandler = api.NewSessionShareHandler(s.workspaceShareSvc, authz)
	s.sharePublicHandler = api.NewSharePublicHandler(s.workspaceShareSvc, s.queries, s.agentProxy, s.agentProxy.GetHub())

	// Events handler (eventBus already initialized above)
	s.eventsHandler = api.NewEventsHandler(s.eventBus)
	s.eventsHandler.Authz = authz
	s.agentProxy.SetEventBus(s.eventBus)

	// Bridge permission / ask-user events from the event bus to the SessionHub
	// so the frontend's /ws/sse channel receives them in real-time. Without this
	// bridge, the agent-sse-store never sees permission_request/permission_decided
	// events, and the in-chat permission prompt cards only appear on page refresh
	// (when the REST load() fallback in ChatPanel's useEffect runs).
	permCh := s.eventBus.Subscribe()
	proxyHub := s.agentProxy.GetHub()
	go func() {
		defer s.eventBus.Unsubscribe(permCh)
		for evt := range permCh {
			switch evt.Type {
			case event.EventPermissionRequest, event.EventPermissionDecided,
				event.EventAskUserRequest, event.EventAskUserDecided:
				proxyHub.Broadcast(evt.WorkspaceId, evt)
			}
		}
	}()

	// Notify handler (WebSocket push notifications)
	s.notifyHandler = api.NewNotifyHandler(s.notifyHub)
	s.notifyHandler.Authz = authz

	// Wire notifyHub into services that broadcast
	s.agentProxy.SetNotifyHub(s.notifyHub)
	// Wire workspace alert resolver so agent_done events carry should_alert_user_ids.
	// MUST be called before any agent session starts (i.e., before srv.Serve
	// or RecoverReviewTimers). The resolver is read without lock from session
	// goroutines; see agentproxy.AgentProxy.SetWorkspaceAlertResolver doc.
	s.agentProxy.SetWorkspaceAlertResolver(s.sessionSvc)

	// Queue handler — broadcast via SessionHub so events reach frontend /ws/sse
	hub := s.agentProxy.GetHub()
	s.queueHandler = api.NewQueueHandler(s.queries, db, s.notifyHub, func(workspaceID int64, eventType, content string) {
		hub.Broadcast(workspaceID, event.NewOutputEvent(eventType, content, "", "system", workspaceID))
	}, s.sessionSvc)
	s.queueHandler.Authz = authz

	// Schedule handler and scheduler service
	s.scheduleHandler = api.NewScheduleHandler(s.queries, s.sessionSvc)
	s.scheduleHandler.Authz = authz
	s.scheduleHandler.SetDB(db)
	s.scheduler = scheduler.New(s.queries, s.agentProxy)
	s.scheduler.SetNotifyHub(s.notifyHub)
	s.scheduler.SetDB(db)
	s.botAutomationSvc.SetScheduler(s.scheduler)
	s.scheduler.SetLicenseGate(func() bool { return s.licenseSvc.AllowRun() })
	s.scheduleHandler.SetOnChanged(func(scheduleID int64, deleted bool) {
		s.scheduler.OnScheduleChanged(context.Background(), scheduleID, deleted)
	})
	s.scheduleHandler.SetTriggerNow(s.scheduler.TriggerNow)
	// Unified schedule overview (sidebar 定时任务 panel): aggregates every
	// scheduling source and consults the live scheduler to drop zombie rows.
	s.scheduleOverviewSvc = service.NewScheduleOverviewService(s.queries, db, s.cfg.DataDir)
	s.scheduleOverviewSvc.SetRuntime(s.scheduler)
	s.scheduleOverviewSvc.SetSystemConfig(service.ScheduleOverviewSystemConfig{
		IntegrationHealthEnabled:   s.cfg.IntegrationHealth.Enabled,
		IntegrationHealthSweepCron: s.cfg.IntegrationHealth.SweepCron,
		BotMemoryUpkeepInterval:    service.DefaultBotMemoryUpkeepInterval,
	})
	s.scheduleOverviewHandler = api.NewScheduleOverviewHandler(s.scheduleOverviewSvc, s.queries, authz, db)
	// The managed-task path creates schedules directly (via
	// create_managed_task); wire it to the same scheduler registration path so
	// new tasks fire without a server restart.
	s.managedTaskHandler.SetDB(db)
	s.managedTaskHandler.SetScheduleChanged(func(scheduleID int64, deleted bool) {
		s.scheduler.OnScheduleChanged(context.Background(), scheduleID, deleted)
	})
	// Auto-resume on rate limit: agentproxy calls back into the scheduler to
	// create a one-shot schedule at the reset time so the workspace continues
	// its queued work on its own once the window lifts.
	s.agentProxy.SetRateLimitScheduler(s.scheduler)

	// Wire attention rollback: when agent errors, push user message back to queue
	s.agentMgr.SetQueueRollback(func(ctx context.Context, workspaceID int64) {
		session := s.agentProxy.GetSession(workspaceID)
		if session == nil {
			return
		}
		userMsgId := session.TurnUserMsgId()
		if userMsgId == "" {
			return
		}
		msg, err := s.queries.GetSessionMessage(ctx, userMsgId)
		if err != nil {
			slog.Error("rollback: get user message", "error", err, "workspaceID", workspaceID)
			return
		}
		// Idempotent check
		retryCount, err := s.queries.SessionHasRetryItem(ctx, workspaceID)
		if err == nil && retryCount > 0 {
			return
		}
		minPos, _ := s.queries.GetMinSessionQueuePosition(ctx, workspaceID)
		_, err = s.queries.CreateSessionSessionQueueItem(ctx, store.CreateSessionSessionQueueItemParams{
			SessionID: workspaceID,
			Content:   msg.Content,
			Position:  minPos - 1000,
			Source:    "retry",
		})
		if err != nil {
			slog.Error("rollback: create queue item", "error", err, "workspaceID", workspaceID)
			return
		}
		slog.Info("rollback: pushed failed message to queue front", "workspaceID", workspaceID)
		hub.Broadcast(workspaceID, event.NewOutputEvent(event.EventQueueUpdate, "", "", "system", workspaceID))
	})

	// Recover review timers for workspaces that were in "needs_review" before restart
	s.agentMgr.RecoverReviewTimers(context.Background())

	// Recover and start scheduler
	if err := s.scheduler.RecoverOnStartup(context.Background()); err != nil {
		slog.Warn("recover scheduler failed", "error", err)
	}
	s.scheduler.Start()

	// Relay account + mobile pairing service (stays idle until StartRelay is called
	// with the real local base URL, typically right after Listen binds the addr).
	s.relaySvc = service.NewRelayService()
	s.relayHandler = api.NewRelayHandler(s.relaySvc)
	s.shellHandler = api.NewShellHandler(!s.cfg.Auth.Enabled)
	// Browser-hosted agent-CLI login (runs `claude` / `codex login` in a
	// server-side PTY bridged to xterm.js). Unlike shellHandler's native-window
	// launch this works in the team-edition container, which is the only way team
	// users can authenticate the CLIs at all (#677).
	s.cliLoginHandler = api.NewCLILoginHandler()
	// Autostart (launch-at-login) is only meaningful when niuniu-desktop
	// spawned us and passed its executable path; otherwise reports unsupported.
	s.autostartHandler = api.NewAutostartHandler(os.Getenv("NIUNIU_PERSONAL_EXE"))

	// Org service and handlers
	s.orgSvc = service.NewOrgService(s.queries, db, authz)
	s.orgSvc.SetAgentManager(s.agentMgr)      // terminate PTY sessions on member removal
	s.orgSvc.SetNotifyHub(s.notifyHub)        // close WS notification streams on member removal
	s.orgSvc.SetSSEHub(s.agentProxy.GetHub()) // close SSE streams on member removal (best-effort; see DisconnectUser TODO)
	s.orgHandler = api.NewOrgHandler(s.orgSvc)
	s.meHandler = api.NewMeHandler(s.orgSvc)

	// Admin user-resource service + handler (view/delete a user's personal
	// resources + one-click account purge). Composes the per-resource services
	// (reusing their git/worktree/dir cleanup) and OrgService (member removal).
	s.adminUserSvc = service.NewAdminUserService(
		s.queries, db, s.cfg.DataDir,
		s.projectSvc, s.sessionSvc, s.repositorySvc, s.orgSvc, authz)
	s.adminUserSvc.SetAgentManager(s.agentMgr)      // stop the user's PTY sessions on purge
	s.adminUserSvc.SetNotifyHub(s.notifyHub)        // close WS notify streams on purge
	s.adminUserSvc.SetSSEHub(s.agentProxy.GetHub()) // close SSE streams on purge
	s.adminUserHandler = api.NewAdminUserHandler(s.adminUserSvc)

	// User service and handler
	s.userSvc = service.NewUserService(s.queries, db, authz)
	s.usersHandler = api.NewUsersHandler(s.userSvc)

	// External issue tracker integration (M1).
	// The integration master key lives in the OS keychain (macOS Keychain /
	// Windows Credential Manager / Linux Secret Service). A pre-existing
	// plaintext ~/.niuniu/integration_secret is migrated into the keychain and
	// deleted; hosts without a Secret Service degrade to that file, loudly.
	// Failure here is fatal because we never silently fall back to plain-text
	// storage of provider tokens (spec §4.5 / §8.2).
	intgOutcome, err := crypto.LoadIntegrationKeyring(cfg.DataDir)
	if err != nil {
		panic("load integration secret: " + err.Error())
	}
	keyring := intgOutcome.Keyring
	s.intgKeyring = keyring
	// Local credential proxy (issue #733): scene-injected MCP secrets
	// (${cred:...} in an http/sse header) are replaced by a loopback pointer
	// token instead of being written into the agent-readable .mcp.json. Sealed
	// with the integration keyring so a token survives a restart; the live
	// credential is resolved per request from the projector.
	if s.sceneProjector != nil {
		s.credProxySvc = service.NewCredProxyService(keyring, mcpGen.APIBase, s.sceneProjector.ResolveProxyTarget)
		s.sceneProjector.SetCredentialProxy(s.credProxySvc)
	}
	// Legacy registry (empty — all adapters removed). Kept for
	// ExternalCredentialService constructor compatibility; Verify now
	// returns "provider not found" which is acceptable since the new
	// proxy architecture does not need pre-flight credential checks.
	intgRegistry := integration.NewRegistry()
	s.extCredSvc = service.NewExternalCredentialService(s.queries, db, keyring, intgRegistry)
	// Org-credential usage policy (issue #742): "which projects/workspaces may
	// use this org credential", enforced at the service layer. Personal
	// credentials are exempt, so single-user behavior is unchanged.
	s.credUsagePolicySvc = service.NewCredentialUsagePolicyService(s.queries, db, s.extCredSvc, authz)
	s.extCredHandler = api.NewExternalCredentialHandler(s.extCredSvc, authz, s.credUsagePolicySvc)
	// Back-fill the scene projector's credential service so scene MCP env
	// ${cred:alias.field} placeholders resolve to the owner+user decrypted value.
	if s.sceneProjector != nil {
		s.sceneProjector.SetExternalCredentialService(s.extCredSvc)
		// Refresh office-mail workspaces' config.toml when a mailbox credential
		// is changed/deleted, so no stale password snapshot lingers (spec §8 C4).
		s.extCredSvc.SetChangeHook(s.sceneProjector.ReprojectImapWorkspaces)
	}

	// Project ↔ external-tracker bindings. The UI uses List/Add/Delete to
	// register which GitHub repo / TAPD workspace each niuniu project maps
	// to; AI then reads the binding via MCP and dispatches actual API calls
	// through the external-proxy service. Browse() on the service still
	// exists but is no longer routed — adapters were removed when the
	// proxy architecture replaced them.

	s.extSourceSvc = service.NewExternalSourceService(s.queries, db, s.extCredSvc, intgRegistry, authz, s.credUsagePolicySvc)

	// Per-user git remote credentials (v5 Phase 2): SSH keys materialize for
	// PTY GIT_SSH_COMMAND injection; token kind authenticates server-side
	// clones. Consumed by AgentManager (PTY spawn) and RepositoryService
	// (staging clone) — wired here so both see the same store.
	s.gitRemoteCredSvc = service.NewGitRemoteCredentialService(db, keyring)
	s.gitRemoteCredSvc.SetMaterializeDir(filepath.Join(s.cfg.DataDir, "git-ssh"))
	s.agentMgr.SetGitRemoteCredentialService(s.gitRemoteCredSvc)
	s.repositorySvc.SetGitRemoteCredentialService(s.gitRemoteCredSvc)
	// Workspace-level pull/push authenticates and guards egress the same way the
	// repository panel does.
	s.gitOpsSvc.WithGitRemoteCredentials(s.gitRemoteCredSvc)
	// The agentproxy chat backend spawns the same agent CLI outside a PTY; give
	// it the same git credential environment the PTY paths get.
	agentproxy.SetGitRemoteEnvFunc(s.agentMgr.GitRemoteEnvForWorkspace)
	s.gitRemoteCredHandler = api.NewGitRemoteCredentialHandler(s.gitRemoteCredSvc)

	// External API proxy — generic, schema-driven replacement for all
	// old provider adapters and L4 work-item tools.
	providerSvc := service.NewExternalProviderService(s.queries, db)
	// Seed built-in providers (github) on every boot. Idempotent: existing
	// rows by name are skipped so user customizations stick.
	if n, err := providerSvc.SeedSystem(context.Background()); err != nil {
		slog.Warn("seed system providers", "err", err)
	} else if n > 0 {
		slog.Info("seeded system providers", "count", n)
	}
	// Release providers that used to be system-seeded (TAPD) but now ship as
	// regular user providers, so their rows become editable/deletable.
	if err := providerSvc.DemoteDeprecatedSystemProviders(context.Background()); err != nil {
		slog.Warn("demote deprecated system providers", "err", err)
	}
	proxySvc := service.NewExternalProxyService(s.queries, db, providerSvc, s.extCredSvc, authz, s.credUsagePolicySvc)
	s.externalProviderSvc = providerSvc
	s.externalProxySvc = proxySvc
	s.botAutomationSvc.SetConnectorInvoker(&service.ExternalProxyConnectorInvoker{Proxy: proxySvc})
	s.botPolicySvc.SetConnectorInvoker(&service.ExternalProxyBotConnectorInvoker{Proxy: proxySvc})
	s.mcpGateway = service.NewMCPGateway(s.queries, providerSvc, s.extCredSvc, proxySvc.HTTPClient())
	s.integrationAuditSvc = service.NewIntegrationAuditService(s.queries)
	// Reproject the owner's office-mail workspaces when the imap write-
	// permission toggle changes, so config.toml (outgoing/SMTP) +
	// permissions.deny refresh to the new state (otherwise the toggle never
	// reaches the materialized files and sending stays disabled until an
	// unrelated reprojection).
	if s.sceneProjector != nil {
		providerSvc.SetImapWritePrefChangeHook(s.sceneProjector.ReprojectImapWorkspacesForOwner)
	}

	// Data integration (M1): SQL data sources. Connectors are stateless
	// today (a short-lived *sql.DB per Execute); the Pool exists so deletes
	// can Evict(id) without a later refactor. The data source config reuses
	// the same integration keyring for AES-GCM encryption.
	s.dataconnRegistry = dataconn.NewRegistry()
	s.dataconnPool = dataconn.NewPool()
	s.dataSourceSvc = service.NewDataSourceService(s.queries, db, keyring, s.dataconnRegistry)
	s.dataSourceHandler = api.NewDataSourceHandler(s.dataSourceSvc, s.dataconnPool)
	s.dataSourceHandler.Authz = s.authzSvc

	// Continuous integration-source health (Epic #726 / #744). The notifier is
	// wired after imbotSvc is constructed (further below); until then alerts are
	// station-in only, which is fine because the sweep starts after wiring.
	s.integrationHealthSvc = service.NewIntegrationHealthService(
		s.queries, db, providerSvc, proxySvc, s.dataSourceSvc,
		service.IntegrationHealthConfig{
			Enabled:          cfg.IntegrationHealth.Enabled,
			FailureThreshold: int64(cfg.IntegrationHealth.FailureThreshold),
		},
	)
	s.integrationHealthSvc.SetEventBus(s.eventBus)
	// Schedule the sweep on the EXISTING scheduler's cron engine (no second
	// scheduler). Each source is still gated by its own probe_interval_seconds,
	// so the sweep cadence only controls how often the due-check runs.
	if cfg.IntegrationHealth.Enabled {
		s.scheduler.RegisterHealthSweep(cfg.IntegrationHealth.SweepCron, s.integrationHealthSvc.RunSweep)
	}

	// Integration draft pipeline (Epic #726 / #734): the controlled path from an
	// AI-authored candidate to a live integration. Constructed after the health
	// service because publishing flips a target's enabled flag through it.
	s.integrationDraftSvc = service.NewIntegrationDraftService(
		s.queries, providerSvc, s.dataSourceSvc, proxySvc, s.integrationHealthSvc)

	// Sandbox operation functions (Epic #726 / #739): the serverless escape
	// hatch for integrations the declarative path cannot express. Constructed
	// after the proxy because every call it makes egresses through it, and
	// wired into the draft pipeline because a function publishes only as part
	// of a reviewed provider draft.
	s.functionSvc = service.NewOperationFunctionService(s.queries, s.db, providerSvc, proxySvc)
	s.integrationDraftSvc.SetFunctionService(s.functionSvc)

	// Generic one-time credential links (issue #727). Depends on both encrypted
	// stores, so it is constructed after them.
	s.credOnboardingSvc = service.NewCredentialOnboardingService(s.queries, s.extCredSvc, s.dataSourceSvc)
	// The connection pipeline composes the pieces above. It deliberately owns
	// no storage of its own: a connection is a view over providers,
	// credentials and project bindings.
	s.connectionSvc = service.NewConnectionService(
		s.queries, db, providerSvc, s.extCredSvc, s.extSourceSvc,
		s.integrationDraftSvc, s.credOnboardingSvc, proxySvc, authz, s.credUsagePolicySvc)
	s.credOnboardingHandler = api.NewCredentialOnboardingHandler(s.credOnboardingSvc, s.authzSvc)

	// Data proxy: the three-layer gate (read/write separation, data-scope
	// authorization, per-op confirmation via PermissionService) + audit. The
	// /mcp/data-proxy/query handler and the run_data_query MCP tool drive it.
	s.dataProxySvc = service.NewDataProxyService(s.dataSourceSvc, s.dataconnRegistry, s.permService, s.queries)

	// Operable capability descriptions (Epic #726 / #738). Depends on the
	// provider, data-source and project-external-source services it resolves
	// targets through.
	s.capabilitySvc = service.NewCapabilityService(s.queries, db, providerSvc, s.dataSourceSvc, s.extSourceSvc)

	// Data dashboards (M1): saved queries / dashboards / panels. PanelData
	// reuses the data proxy gate, so the dashboard service depends on it.
	s.dashboardSvc = service.NewDashboardService(s.queries, s.dataSourceSvc, s.dataconnRegistry, s.dataProxySvc)
	s.dashboardHandler = api.NewDashboardHandler(s.dashboardSvc, authz)

	// Knowledge base (KB base1): the full-text index lives behind kbindex.Manager
	// (per-owner SQLite sidecar, or shared Postgres tsvector/pg_trgm). On SQLite
	// the raw db arg is ignored; on Postgres it backs the shared index.
	s.kbIndexMgr = kbindex.NewManager(store.Driver, db)
	// Wire the local-source guard to the edition/config decision before any KB
	// ingest can run: personal (auth off) permits reading local paths; hosted
	// (auth on) refuses arbitrary server-file reads. Process-wide by design (the
	// download HTTP client's dial hook is a singleton reading it live).
	service.SetKBAllowLocalSources(cfg.KBAllowLocalSources())
	s.kbSvc = service.NewKBService(s.queries, cfg.DataDir, s.kbIndexMgr)
	// KB base3: MCP kb_search / kb_list surface. Owner + project are derived
	// server-side from the workspace, so visibility is owner-scoped + project-bound.
	s.kbHandler = api.NewKBHandler(s.kbSvc, db)
	// KB base4 (C ability): expose bound KB dataset dirs to the workspace agent
	// for direct read-only Read/Grep/Glob. Resolved per spawn so it tracks
	// current bindings; same owner+project visibility gate as kb_search.
	s.agentProxy.SetKBResolver(service.NewAgentProxyKBResolver(s.kbSvc))

	// Operable capability descriptions (Epic #726 / #738): inject the bound
	// providers'/data sources' capability sections into the workspace instruction
	// file at spawn, so the agent knows what it can call and how. Resolved per
	// spawn so a republished contract is reflected on the next start.
	s.agentProxy.SetCapabilityResolver(service.NewAgentProxyCapabilityResolver(s.capabilitySvc))

	// Bot runtime context (design 2026-12-23 section 6): inject the assembled
	// SOUL / memory / task / policy / tools context into Bot-owned workspace
	// instruction files at spawn, with scope loading timing enforced server-side.
	s.agentProxy.SetBotContextResolver(service.NewAgentProxyBotContextResolver(s.botContextSvc))
	// Push operational-layer asset changes into live Bot workspaces (instruction
	// file refresh + generated SOUL.md/MEMORY.md + in-session update notice).
	s.botAssetSvc.SetContextRefresher(service.NewBotContextRefresher(s.agentProxy))
	// Memory mutations and Bot settings/task-workspace provisioning refresh the
	// generated workspace config files and managed context block immediately.
	s.botMemorySvc.SetContextRefresher(service.NewBotContextRefresher(s.agentProxy))
	s.botSvc.SetContextRefresher(service.NewBotContextRefresher(s.agentProxy))

	// Knowledge-base management UI (Epic #496 · #498): REST layer over #497's
	// KBService + raw-SQL lifecycle/binding columns. Drives the settings panel.
	s.knowledgeBaseHandler = api.NewKnowledgeBaseHandler(s.kbSvc, db, s.cfg.DataDir)
	s.knowledgeBaseHandler.Authz = s.authzSvc

	// IM Bot remote channels (Epic #555). One shared adapter registry backs both
	// the ConnectorManager (inbound long connections, W2) and the service/
	// dispatcher (outbound Push). Credentials are AES-GCM encrypted with the same
	// keyring as other server-side credentials (deploy-safe on headless Linux);
	// only the service layer decrypts, so imbot/ stays free of integration/.
	imbotAdapters := map[imbot.ChannelType]imbot.ChannelAdapter{
		imbot.ChannelLark:     lark.New(),
		imbot.ChannelTelegram: telegram.New(),
		imbot.ChannelDingTalk: dingtalk.New(),
		imbot.ChannelWework:   wework.New(),
		imbot.ChannelWechat:   wechat.New(),
	}
	s.imbotSvc = service.NewIMBotService(s.queries, db, keyring, s.authzSvc, imbotAdapters)
	s.imbotSvc.SetEventBus(s.eventBus)
	s.imbotSvc.SetBotService(s.botSvc)
	s.imbotSvc.SetBotApprovalService(s.askUserService)
	s.imbotSvc.SetPolicyService(s.botPolicySvc)
	s.imbotSvc.SetBotMemoryService(s.botMemorySvc)
	s.botHandler.IM = s.imbotSvc
	s.botSvc.SetTaskNotifier(s.imbotSvc)
	s.botAutomationSvc.SetIMDeliverer(s.imbotSvc)
	// Health alerts now reach both channels: station-in hub + IM Bot (#744).
	s.integrationHealthSvc.SetNotifier(&integrationHealthNotifier{hub: s.notifyHub, imbotSvc: s.imbotSvc})
	// Egress data-governance alerts (#747) use the same two channels. The
	// personal edition only ever warns, so this notifier never gates a call.
	s.externalProxySvc.SetEgressAlertNotifier(&egressAlertNotifier{hub: s.notifyHub, imbotSvc: s.imbotSvc})
	// The audit READ side flags an over-threshold body using the SAME warn
	// threshold the write side used (the row persists the byte count, the flag
	// is derived), so the two never disagree.
	s.integrationAuditSvc.SetEgressPolicy(s.externalProxySvc.EgressPolicy())
	// Sandbox operation-function anomalies (#739) use the same two channels, so
	// an abnormal call during a function's first-run observation window reaches
	// the owner instead of only landing in an audit table.
	if s.functionSvc != nil {
		s.functionSvc.SetAlertNotifier(&functionAlertNotifier{hub: s.notifyHub, imbotSvc: s.imbotSvc})
	}
	// Inbound (W2): route incoming IM messages into the channel's bound project
	// via the generalized RouteInProject, deliver to the workspace agent, and
	// write permission-button decisions back through PermissionService. The
	// dispatch service reuses the shared kanban/workspace services and its own
	// classifier instance.
	s.imbotSvc.SetInbound(s.agentProxy, s.permService)
	// The calibration queue's accept path reuses the IM executor, so a pending
	// decision creates (or resumes) the same task an automatic accept would.

	// GitHub Source adapter (Epic #755 / design §6.10): poll bound repos,
	// normalize events, and run them through the same Intake pipeline. Polling is
	// outbound only, so the personal edition needs no public webhook endpoint.
	// Outbound half: a finished turn in a workspace bound to a PR/issue thread
	// is posted back as a comment. Guarded by the owner's github write grant and
	// idempotent per turn (see github_reply.go).
	// Email Source, IMAP transport (design §6.2): the personal edition polls a
	// bound mailbox read-only (BODY.PEEK[], never \Seen, never delete). Its
	// cursor is UIDVALIDITY + UID, so the poller resumes where it stopped.
	// Team-edition inbound Sources (design §6.10): GitHub webhook plus the
	// email/generic webhook adapters. They normalize to the same Trigger shape
	// and run through the same Intake pipeline as polling, so dedupe, actor
	// scope, the daily cap and audit are identical.
	// Binding management (design §10.1): ci/email/webhook share one service.
	// PollNow reuses the IMAP poller wired just above; without it the poll
	// endpoint reports "poller not wired" instead of pretending to poll.
	// Mission control renders the per-binding delivery health group.
	// Let a user answer an agent's ask_user question by tapping an option button in
	// the chat (the outbound question card carries option buttons).
	s.imbotSvc.SetAskUserDecider(s.askUserService)
	s.imbotConnMgr = imbot.NewConnectorManager(s.imbotSvc, imbotAdapters, s.imbotSvc.HandleInbound)
	s.imbotSvc.SetConnectorManager(s.imbotConnMgr)
	s.imbotHandler = api.NewIMBotHandler(s.imbotSvc, s.authzSvc, s.db)

	// Team-edition integration authorization approvals (issue #741). Org-scoped
	// only: user-owned (personal) resources never enter this queue, so single-
	// user behaviour is byte-identical. The revoker reclaims a departing
	// member's pending approvals, project-admin grants, org credentials and
	// unused credential links.
	s.projectMemberSvc = service.NewProjectMemberService(s.queries, authz)
	s.integrationApprovalSvc = service.NewIntegrationApprovalService(
		s.queries, authz, newApprovalNotifier(s.notifyHub))
	s.orgSvc.SetMemberIntegrationRevoker(&service.IntegrationMemberRevoker{
		Approvals:   s.integrationApprovalSvc,
		Projects:    s.projectMemberSvc,
		Credentials: s.extCredSvc,
		Onboarding:  s.imbotSvc,
		CredLinks:   s.credOnboardingSvc,
	})
	s.approvalHandler = api.NewIntegrationApprovalHandler(s.integrationApprovalSvc, s.projectMemberSvc, s.authzSvc)
	// Escalate pending approvals that outlive their deadline so a stale card
	// cannot hang forever. Runs more often than the daily prune (TTL is 24h).
	s.startApprovalEscalator()
	s.imbotDispatcher = service.NewIMBotDispatcher(s.eventBus, s.queries, s.imbotSvc, imbotAdapters)
	// Backfill credential fingerprints for legacy channels so the one-bot-per-app
	// UNIQUE constraint is enforceable (blocks a second channel for the same app);
	// leftover duplicates are logged, not deleted. Best-effort before connections start.
	s.imbotSvc.BackfillCredentialFingerprints(context.Background())
	// Establish outbound long connections for every active stream channel and
	// begin dispatching outbound notifications. Connections are process-held and
	// re-established from the store on restart.
	if err := s.imbotConnMgr.Start(context.Background()); err != nil {
		slog.Warn("imbot: connector manager start failed", "error", err)
	}
	s.imbotDispatcher.Start()

	if err := s.botAutomationSvc.Start(context.Background()); err != nil {
		slog.Warn("bot automation start failed", "error", err)
	}
	s.botSvc.StartTaskAutomation(context.Background(), s.eventBus)

	s.setupRoutes()
	go s.autoResumeNodeJoin()
	return s
}

// SetLocalBaseURL records the loopback base URL the control plane is listening
// on (used as the forward target of the node-dedicated LAN gateway).
func (s *Server) SetLocalBaseURL(u string) {
	s.serverMu.Lock()
	s.localBaseURL = strings.TrimRight(strings.TrimSpace(u), "/")
	s.serverMu.Unlock()
}

func (s *Server) getLocalBaseURL() string {
	s.serverMu.RLock()
	defer s.serverMu.RUnlock()
	return s.localBaseURL
}

// EnableNodeGateway starts (or updates) the node-dedicated LAN gateway. When
// localBaseURL is empty the loopback URL recorded by SetLocalBaseURL (or
// 127.0.0.1:<server.port>) is used. Only loopback targets are accepted.
func (s *Server) EnableNodeGateway(ctx context.Context, localBaseURL string, waiting bool) (nodegateway.Status, error) {
	if strings.TrimSpace(localBaseURL) != "" {
		s.SetLocalBaseURL(localBaseURL)
	}
	if s.nodeGateway == nil {
		return nodegateway.Status{}, errors.New("node gateway not initialized")
	}
	target := s.getLocalBaseURL()
	if target == "" && s.cfg != nil && s.cfg.Server.Port > 0 {
		target = fmt.Sprintf("http://127.0.0.1:%d", s.cfg.Server.Port)
	}
	if target == "" {
		return s.nodeGateway.Status(), errors.New("node gateway: local control plane URL unavailable")
	}
	if err := s.nodeGateway.SetTargetURL(target); err != nil {
		return s.nodeGateway.Status(), err
	}
	s.nodeGateway.SetWaiting(waiting)
	return s.nodeGateway.Start(ctx)
}

// DisableNodeGateway stops the node-dedicated LAN listener and mDNS.
func (s *Server) DisableNodeGateway(ctx context.Context) error {
	if s.nodeGateway == nil {
		return nil
	}
	return s.nodeGateway.Stop(ctx)
}

// SetNodeGatewayWaiting toggles discovery/waiting state without stopping it.
func (s *Server) SetNodeGatewayWaiting(waiting bool) {
	if s.nodeGateway != nil {
		s.nodeGateway.SetWaiting(waiting)
	}
}

// NodeGatewayStatus returns the current gateway status.
func (s *Server) NodeGatewayStatus() nodegateway.Status {
	if s.nodeGateway == nil {
		return nodegateway.Status{}
	}
	return s.nodeGateway.Status()
}

// NodeGateway exposes the LAN gateway for tests/embedding.
func (s *Server) NodeGateway() *nodegateway.Gateway { return s.nodeGateway }

// NodeJoinManager exposes the embedded node-join runtime (tests/embedding).
func (s *Server) NodeJoinManager() *nodejoin.Manager { return s.nodeJoinMgr }

// AutoStartNodeGateway starts the LAN gateway when this control plane already
// has paired nodes so they can reconnect through the stable gateway port. When
// no nodes exist the gateway stays closed until the user opens "add node".
func (s *Server) AutoStartNodeGateway(ctx context.Context) {
	base := s.getLocalBaseURL()
	if base == "" || s.nodeGateway == nil || s.db == nil {
		return
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE status != 'removed'`).Scan(&count); err != nil {
		slog.Warn("node gateway: count nodes failed", "error", err)
		return
	}
	if count == 0 {
		return
	}
	if _, err := s.EnableNodeGateway(ctx, base, false); err != nil {
		slog.Warn("node gateway: auto-start failed", "error", err)
	}
}

func (s *Server) autoResumeNodeJoin() {
	if s.nodeJoinMgr == nil {
		return
	}
	if _, err := s.nodeJoinMgr.Resume(context.Background()); err != nil && !errors.Is(err, nodejoin.ErrJoinClosed) {
		slog.Warn("node join: auto-resume failed", "error", err)
	}
}

// StartRelay starts the relay tunnel goroutine iff credentials are in the
// OS keychain. Pass the local base URL the tunnel should forward inbound
// mobile requests to (typically "http://" + listener.Addr().String()).
// Safe no-op if no credentials are saved yet.
func (s *Server) StartRelay(ctx context.Context, localBaseURL string) {
	if s.relaySvc == nil {
		return
	}
	s.relaySvc.SetLocalBaseURL(localBaseURL)
	s.relaySvc.Start(ctx)
}

// Listen binds a TCP listener at addr. Pass "127.0.0.1:0" for ephemeral port.
// Use ln.Addr() on the returned listener to discover the actual bound port.
func (s *Server) Listen(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}

// Serve runs the HTTP engine on a pre-bound listener. Blocks until error.
func (s *Server) Serve(ln net.Listener) error {
	return s.engine.RunListener(ln)
}

// Run is retained for backward compatibility (tests, any other callers).
func (s *Server) Run(addr string) error {
	ln, err := s.Listen(addr)
	if err != nil {
		return err
	}
	return s.Serve(ln)
}

// Shutdown releases background resources (hub ping loop, etc.).
// Call when the server is shutting down.
func (s *Server) Shutdown() {
	if s.botUpkeepCancel != nil {
		s.botUpkeepCancel()
	}
	if s.relaySvc != nil {
		s.relaySvc.Stop()
	}
	if s.nodeJoinMgr != nil {
		_ = s.nodeJoinMgr.Close()
	}
	if s.nodeGateway != nil {
		gctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.nodeGateway.Stop(gctx)
		cancel()
	}
	if s.botAutomationSvc != nil {
		s.botAutomationSvc.Stop()
	}
	if s.scheduler != nil {
		s.scheduler.Stop()
	}
	if s.imbotDispatcher != nil {
		s.imbotDispatcher.Stop()
	}
	if s.imbotConnMgr != nil {
		s.imbotConnMgr.Stop()
	}
	if s.eventBus != nil {
		s.eventBus.Close()
	}
	if s.notifyHub != nil {
		s.notifyHub.Stop()
	}
	if s.agentProxy != nil {
		s.agentProxy.Stop()
	}
	if s.kbIndexMgr != nil {
		s.kbIndexMgr.Close()
	}
}

// Engine returns the Gin engine for testing purposes
// BotAssetSvc exposes the operational-layer asset service for in-process
// internal callers and tests that need to mint a signed Bot/Owner/Run context.
func (s *Server) BotAssetSvc() *service.BotAssetService { return s.botAssetSvc }

func (s *Server) BotConnectorSvc() *service.BotConnectorService { return s.botConnectorSvc }

func (s *Server) BotSkillSvc() *service.BotSkillService { return s.botSkillSvc }

func (s *Server) BotPolicySvc() *service.BotPolicyService { return s.botPolicySvc }

func (s *Server) BotSafetySvc() *service.BotSafetyService { return s.botSafetySvc }

func (s *Server) BotObservabilitySvc() *service.BotObservabilityService { return s.botObservabilitySvc }

// BotMemorySvc exposes the four-scope memory and upkeep service for tests.
func (s *Server) BotMemorySvc() *service.BotMemoryService { return s.botMemorySvc }

// BotMemoryAutoSvc exposes the automatic Bot memory extraction pipeline for tests.
func (s *Server) BotMemoryAutoSvc() *service.BotMemoryAutoCapture { return s.botMemoryAutoSvc }

// EventBus exposes the in-process event bus for tests that exercise
// event-driven pipelines (e.g. automatic Bot memory extraction).
func (s *Server) EventBus() *event.Bus { return s.eventBus }

// AgentProxy exposes the in-memory agent proxy (tests use RemoveSession to
// simulate a server restart for a workspace).
func (s *Server) AgentProxy() *agentproxy.AgentProxy { return s.agentProxy }

func (s *Server) Engine() *gin.Engine {
	return s.engine
}
