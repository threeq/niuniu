package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/completion"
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
	"github.com/niuniu-dev/niuniu/internal/notify"
	"github.com/niuniu-dev/niuniu/internal/opsbot"
	"github.com/niuniu-dev/niuniu/internal/opsbot/browser"
	"github.com/niuniu-dev/niuniu/internal/opsbot/packs"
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
	projectBlueprintSvc     *service.ProjectBlueprintService
	repositorySvc           *service.RepositoryService
	issueActivitySvc        *service.IssueActivityService
	issueChecklistSvc       *service.IssueChecklistService
	issueCommentSvc         *service.IssueCommentService
	kanbanSvc               *service.KanbanService
	memoryMaintBoard        service.MaintBoard
	epicExecSvc             *service.EpicExecutionService
	checkpointSvc           *service.CheckpointService
	workspaceSvc            *service.WorkspaceService
	localRunnerSvc          *service.LocalRunnerService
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
	notifyHub               *notify.NotificationHub
	notifyHandler           *api.NotifyHandler
	harnessSvc              *service.HarnessService
	harnessHandler          *api.HarnessHandler
	mcpGenerator            *service.MCPConfigGenerator
	mcpRegistry             *service.ClaudeMCPRegistry
	mcpDetector             *service.WorkspaceMCPDetector
	teamHandler             *api.TeamHandler
	workspaceMessageSvc     *service.WorkspaceMessageService
	workspaceMessageHandler *api.WorkspaceMessageHandler
	memorySvc               *service.MemoryService
	memoryHandler           *api.MemoryHandler
	spillSvc                *service.SpillService
	spillHandler            *api.SpillHandler
	cleanupSvc              *service.WorkspaceCleanupService
	cleanupHandler          *api.WorkspaceCleanupHandler
	projectFloorSvc         *service.ProjectFloorService
	projectFloorHandler     *api.ProjectFloorHandler

	// Intake (任务来源) + Completion (自动完成) contract surface (design §6.9).
	intakeSvc            *service.IntakeService
	intakeHandler        *api.IntakeHandler
	githubSourceSvc      *service.GithubSourceService
	githubReplySvc       *service.GithubReplyDispatcher
	emailSourceSvc       *service.EmailSourceService
	webhookSourceSvc     *service.WebhookSourceService
	intakeSourceSvc      *service.IntakeSourceService
	intakeWebhookHandler *api.IntegrationWebhookHandler
	completionSvc        *service.CompletionService
	completionHandler    *api.CompletionHandler
	taskBriefSvc         *service.TaskBriefService
	taskBriefHandler     *api.TaskBriefHandler
	// Mission control: the two independent metric panels + global intake pause.
	missionControlSvc     *service.MissionControlService
	missionControlHandler *api.MissionControlHandler

	// Ops Bot (design 2026-11-06 §12): account/director configuration,
	// approvals, budget and the pack registry.
	opsPackRegistry  *packs.Registry
	opsPackGenerator *packs.Generator
	opsBotSvc        *opsbot.Service
	opsApproval      *opsbot.Approval
	opsBudget        *opsbot.Budget
	opsRisk          *opsbot.Risk
	opsProvisioner   *opsbot.Provisioner
	opsBotHandler    *api.OpsBotHandler
	// Runnable Ops Bot runtime (design 2026-11-06 §15): adapter resolution,
	// publish, engagement dispatch, metrics and the director/review services.
	opsSessions   *browser.SessionManager
	opsWorker     *browser.Worker
	opsResolver   *opsbot.AdapterResolver
	opsLogin      *opsbot.LoginManager
	opsScheduler  *opsTimerScheduler
	opsPublisher  *opsbot.Publisher
	opsEngagement *opsbot.Engagement
	opsDispatcher *opsbot.EngagementDispatcher
	opsMetrics    *opsbot.Metrics
	opsCalendar   *opsbot.Calendar
	opsFeedback   *opsbot.Feedback
	opsDirector   *opsbot.Director
	opsTrend      *opsbot.Trend

	// External credential management (encrypted token storage).
	intgKeyring          *crypto.Keyring
	extCredSvc           *service.ExternalCredentialService
	extCredHandler       *api.ExternalCredentialHandler
	credUsagePolicySvc   *service.CredentialUsagePolicyService
	extSourceSvc         *service.ExternalSourceService
	extSourceHandler     *api.ExternalSourceHandler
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
	opsOnboarding        *opsbot.Onboarding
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
	imbotEmployee   *service.IMBotEmployee

	// Handlers
	projectHandler           *api.ProjectHandler
	botHandler               *api.BotHandler
	repositoryHandler        *api.RepositoryHandler
	issueChecklistHandler    *api.IssueChecklistHandler
	issueCommentHandler      *api.IssueCommentHandler
	issueTimelineHandler     *api.IssueTimelineHandler
	kanbanHandler            *api.KanbanHandler
	managedTaskHandler       *api.ManagedTaskHandler
	epicExecHandler          *api.EpicExecutionHandler
	workspaceHandler         *api.WorkspaceHandler
	tokenUsageHandler        *api.TokenUsageHandler
	providerUsageHandler     *api.ProviderUsageHandler
	workspaceMCPHandler      *api.WorkspaceMCPHandler
	localRunnerHandler       *api.LocalRunnerHandler
	worktreeHandler          *api.WorktreeHandler
	agentHandler             *api.AgentHandler
	reviewHandler            *api.ReviewHandler
	gitOpsHandler            *api.GitOpsHandler
	directoryHandler         *api.DirectoryHandler
	systemDepsHandler        *api.SystemDepsHandler
	fsHandler                *api.FSHandler
	agentProxyHandler        *api.AgentProxyHandler
	slashCommandHandler      *api.SlashCommandHandler
	workspaceOpsHandler      *api.WorkspaceOpsHandler
	checkpointHandler        *api.CheckpointHandler
	videoProjectHandler      *api.VideoProjectHandler
	agentFileHandler         *api.AgentFileHandler
	promptGenHandler         *api.PromptGenHandler
	workspaceTaskHandler     *api.WorkspaceTaskHandler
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
	projectBlueprintHandler  *api.ProjectBlueprintHandler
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
	workspaceShareSvc        *service.WorkspaceShareService
	workspaceShareHandler    *api.WorkspaceShareHandler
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

	labelSvc     *service.LabelService
	labelHandler *api.LabelHandler
	issueHandler *api.IssueHandler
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

	// Projects created before completion policy existed get their
	// completion_settings row + built-in profiles here. Gated on "no settings
	// row" so a project whose profiles the user edited/deleted is not re-seeded
	// on every boot. Best-effort: the resolver falls back to schema defaults.
	if err := completion.BackfillProjectDefaults(context.Background(), store.Wrap(db)); err != nil {
		slog.Warn("completion: backfill project defaults failed", "error", err)
	}

	// Projects created before intake settings existed need explicit rows: the
	// settings UI renders the schema default (observe) for a missing row, but
	// the intake policy loader fails closed to off.
	if err := service.BackfillIntakeProjectDefaults(context.Background(), store.Wrap(db)); err != nil {
		slog.Warn("intake: backfill project defaults failed", "error", err)
	}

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
	s.repositorySvc = service.NewRepositoryService(s.queries, db, authz, s.cfg.DataDir)
	s.issueActivitySvc = service.NewIssueActivityService(s.queries)
	s.issueChecklistSvc = service.NewIssueChecklistService(s.queries)
	s.issueCommentSvc = service.NewIssueCommentService(s.queries)
	s.kanbanSvc = service.NewKanbanService(db, s.queries, s.issueActivitySvc, s.eventBus, s.notifyHub)
	s.workspaceSvc = service.NewWorkspaceService(s.queries, db, &s.cfg.Workspace, s.cfg.DataDir, s.notifyHub, authz)
	s.localRunnerSvc = service.NewLocalRunnerService(s.queries, store.Wrap(db), s.notifyHub)
	s.workspaceSvc.SetPermissionService(s.permService)
	s.workspaceSvc.SetAskUserService(s.askUserService)
	// Wire the event bus so archiving an incomplete Epic-child workspace emits a
	// workspace_completed{success:false} the execution engine can act on.
	s.workspaceSvc.SetEventBus(s.eventBus)
	s.worktreeSvc = service.NewWorktreeService(s.queries, &s.cfg.Workspace)
	s.agentMgr = service.NewAgentManager(s.queries, &s.cfg.Agent)
	s.agentMgr.SetNotifyHub(s.notifyHub)
	s.agentMgr.SetMCPSessionService(s.mcpSessions)
	s.agentMgr.SetPermissionService(s.permService)
	s.agentMgr.SetAskUserService(s.askUserService)
	// mcpWriter is wired after mcpGen is created below.
	s.reviewSvc = service.NewReviewService(s.queries)
	s.gitOpsSvc = service.NewGitOpsService(s.queries, s.notifyHub)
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
	s.projectBlueprintSvc = service.NewProjectBlueprintService(db, s.queries)
	if err := s.projectBlueprintSvc.SeedBuiltins(context.Background()); err != nil {
		slog.Warn("seed builtin project blueprints failed", "error", err)
	}
	// SeedBuiltins is all-or-nothing; backfill builtins added after the initial
	// set into already-seeded DBs (once, respecting later user deletion).
	if err := s.projectBlueprintSvc.BackfillOpenSpecSuperpowers(context.Background()); err != nil {
		slog.Warn("backfill openspec-superpowers blueprint failed", "error", err)
	}
	if err := s.projectBlueprintSvc.BackfillMarketingBlueprints(context.Background()); err != nil {
		slog.Warn("backfill marketing blueprints failed", "error", err)
	}
	if err := s.projectBlueprintSvc.BackfillOpsLoopBlueprints(context.Background()); err != nil {
		slog.Warn("backfill ops-loop blueprints failed", "error", err)
	}
	s.projectBlueprintHandler = api.NewProjectBlueprintHandler(s.projectBlueprintSvc, authz)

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
	s.workspaceSvc.SetMCPGenerator(mcpGen)
	mcpGen.SetLocalRunner(s.localRunnerSvc) // conditional local-runner tool-group injection (#526 子B)
	// NN_CAP_* env for scene-declared capability modules (video-gen) projected
	// into .mcp.json (video-creation plan §3; capability service built above).
	mcpGen.SetCapabilityEnv(service.NewCapabilityBackendEnvResolver(s.queries, s.capabilityBackendSvc))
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
	// Plumb layer service + projector into WorkspaceService so the create path
	// can install the empty base layer + prefill any project-default scenes.
	s.workspaceSvc.SetSceneLayerService(s.sceneLayerSvc)
	s.workspaceSvc.SetSceneProjector(s.sceneProjector)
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

	// Initialize handlers
	s.projectHandler = api.NewProjectHandler(s.projectSvc, s.kanbanSvc, s.projectBlueprintSvc, authz)
	s.projectHandler.DB = db
	s.botHandler = api.NewBotHandler(s.botSvc, authz)
	s.botHandler.DB = db
	s.repositoryHandler = api.NewRepositoryHandler(s.repositorySvc)
	s.repositoryHandler.Authz = authz
	s.repositoryHandler.DB = db
	s.issueChecklistHandler = api.NewIssueChecklistHandler(s.issueChecklistSvc)
	s.issueChecklistHandler.Authz = authz
	s.issueCommentHandler = api.NewIssueCommentHandler(s.issueCommentSvc)
	s.issueCommentHandler.Authz = authz
	// Per-issue execution timeline recorder (spec §23.7). Shared across the floor
	// gate, advance/abandon path, ask_user, and the timeline read endpoint below.
	execEventSvc := service.NewExecEventService(db)
	s.issueTimelineHandler = api.NewIssueTimelineHandler(s.issueCommentSvc, s.issueActivitySvc, execEventSvc)
	s.issueTimelineHandler.Authz = authz
	s.kanbanHandler = api.NewKanbanHandler(s.kanbanSvc, s.issueChecklistSvc)
	// Issue deletion also tears down its workspace(s) with the same
	// uncommitted-changes guard as DELETE /workspaces/:id.
	s.kanbanHandler.WorkspaceSvc = s.workspaceSvc
	s.kanbanHandler.AgentMgr = s.agentMgr
	s.kanbanHandler.Proxy = s.agentProxy
	s.kanbanHandler.Authz = authz

	// Managed-task handler (定时任务): backs the create_managed_task MCP tool —
	// provisions a recurring no-repo workspace + cron schedule over the existing
	// kanban/workspace services.
	s.managedTaskHandler = api.NewManagedTaskHandler(s.kanbanSvc, s.workspaceSvc, s.projectSvc, authz, s.queries, s.projectBlueprintSvc)

	// Label service + handler (Task 10) and issue subresource handler (Task 12).
	// LabelService takes the raw *sql.DB (it wraps once internally); the issue
	// handler shares the kanban service for SetAssignees/SetLabels.
	s.labelSvc = service.NewLabelService(db, authz)
	s.labelHandler = api.NewLabelHandler(s.labelSvc, authz)
	s.issueHandler = api.NewIssueHandler(s.kanbanSvc, authz)
	s.workspaceHandler = api.NewWorkspaceHandler(s.workspaceSvc)
	// Direct workspace creation auto-creates the backing issue in the
	// selected project — a workspace is never issue-less.
	s.workspaceHandler.Kanban = s.kanbanSvc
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
	s.workspaceHandler.Proxy = s.agentProxy
	s.workspaceHandler.AgentMgr = s.agentMgr
	s.workspaceHandler.Q = s.queries
	s.workspaceHandler.DB = db
	s.workspaceHandler.Authz = authz
	s.workspaceHandler.RepoSvc = s.repositorySvc
	s.workspaceHandler.Perm = s.permService
	s.workspaceMCPHandler = api.NewWorkspaceMCPHandler(
		s.workspaceSvc,
		s.mcpRegistry, s.mcpDetector,
		authz,
	)
	s.localRunnerHandler = api.NewLocalRunnerHandler(s.localRunnerSvc, authz)
	// Inbox service backs the /mcp/inbox/{send,read} endpoints. Writes per-
	// recipient JSON under <DataDir>/inbox/<workspace_id>/ — the on-disk shape
	// matches what the legacy niuniu-mcp inbox_* tools produced, so migrating
	// between the two is non-breaking.
	inboxRoot := filepath.Join(cfg.DataDir, "inbox")
	inboxSvc := service.NewInboxService(inboxRoot, s.queries, s.eventBus)
	s.teamHandler = &api.TeamHandler{Q: s.queries, WorkspaceSvc: s.workspaceSvc, EventBus: s.eventBus, InboxSvc: inboxSvc, Authz: authz}
	// Cross-workspace agent messaging (same-project scope). Delivery reuses
	// the agent proxy's normal message path, so an inbound message queues,
	// starts an idle workspace and shows up in its chat like any other.
	s.workspaceMessageSvc = service.NewWorkspaceMessageService(s.queries, s.agentProxy)
	s.workspaceMessageHandler = &api.WorkspaceMessageHandler{Svc: s.workspaceMessageSvc}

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
			if err := s.queries.PruneWorkspaceTokenHourly(ctx, cutoff); err != nil {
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
			if err := s.queries.PruneOrphanedAgentMessages(ctx); err != nil {
				slog.Warn("orphaned agent_messages prune failed", "err", err)
			}
			if err := s.queries.PruneOrphanedWorkspaceSchedules(ctx); err != nil {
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
	// Spill cache for oversized MCP tool results (context-window protection).
	s.spillSvc = service.NewSpillService(s.cfg.DataDir)
	s.spillHandler = api.NewSpillHandler(s.spillSvc)
	s.agentProxy.SetMemoryFileWriter(s.memorySvc)

	// Workspace auto-cleanup: an hourly sweeper runs (a) the global expiry pass
	// for every workspace idle past the server setting workspace.expire_days
	// (0 = off) and (b) per-project policies that delete completed / not-started
	// workspaces idle past the project's retention window (projects.cleanup_enabled,
	// OFF by default). Both delete the linked issue along with the workspace.
	s.cleanupSvc = service.NewWorkspaceCleanupService(s.queries, db, s.workspaceSvc, s.kanbanSvc, s.serverSettingsSvc)
	s.cleanupHandler = api.NewWorkspaceCleanupHandler(s.cleanupSvc, authz)
	// Per-project 底线 command: the single build/test command that must exit 0
	// before an issue may complete. Empty by default (no floor).
	s.projectFloorSvc = service.NewProjectFloorService(db, s.queries)
	s.projectFloorHandler = api.NewProjectFloorHandler(s.projectFloorSvc, authz)
	// Intake + Completion contract surface (design §6.9). The IM service is wired
	// as the decision acceptor further below (it is constructed after this point);
	// until then accept answers 501 rather than consuming the queue entry.
	s.intakeSvc = service.NewIntakeService(db, s.queries)
	s.intakeHandler = api.NewIntakeHandler(s.intakeSvc, authz)
	s.intakeHandler.ProviderEnv = s.kanbanSvc
	s.completionSvc = service.NewCompletionService(db, s.queries)
	s.completionHandler = api.NewCompletionHandler(s.completionSvc, authz)
	s.taskBriefSvc = service.NewTaskBriefService(s.queries, store.Wrap(db))
	s.taskBriefHandler = api.NewTaskBriefHandler(s.taskBriefSvc, authz)
	// Mission control reads across the Intake/Completion tables, so it is built
	// after intakeSvc (it reuses its pause get/set) and owns no writes of its own.
	s.missionControlSvc = service.NewMissionControlService(store.Wrap(db), s.queries, authz, s.intakeSvc)
	s.missionControlHandler = &api.MissionControlHandler{Svc: s.missionControlSvc, DB: db}
	// Ops Bot (design 2026-11-06 §12). The credential-link service is wired
	// after it is constructed further below.
	s.initOpsBot(authz)
	// Builtin packs are product-owned: advance bots pinned to an older seed
	// version so a shipped recipe fix reaches them without user action.
	s.backfillBuiltinPackVersions(context.Background())
	// Delivery health (design §12): intake events/decisions are the durable half;
	// this in-memory tracker carries the 401/400/duplicate signals that are
	// deliberately not recorded as events. One instance is shared by the inbound
	// adapters, the poller and the read paths.
	deliveryHealth := service.NewDeliveryHealthTracker()
	deliveryHealth.SetAlertHandler(func(a service.DeliveryAlert) {
		var ownerType string
		var ownerID int64
		if p, err := s.queries.GetProject(context.Background(), a.ProjectID); err == nil {
			ownerType, ownerID = p.OwnerType, p.OwnerID
		}
		name := ""
		if row, err := s.queries.GetProjectExternalSource(context.Background(), a.BindingID); err == nil {
			name = row.SourceKey
		}
		s.notifyHub.Broadcast(notify.Notification{
			Topic:  notify.TopicIntakeHealth,
			Action: "alert",
			ID:     a.BindingID,
			Extra: map[string]any{
				"source_id":   a.BindingID,
				"project_id":  a.ProjectID,
				"name":        name,
				"source_kind": a.Provider,
				"provider":    a.Provider,
				"reason_code": a.ReasonCode,
				"message":     a.Message,
			},
			OwnerType: ownerType,
			OwnerID:   ownerID,
		})
	})
	// PATCH /api/issues/:id carries completion_profile_id; the kanban handler owns
	// that route, so give it the completion service.
	s.kanbanHandler.Completion = s.completionSvc
	s.worktreeHandler = api.NewWorktreeHandler(s.worktreeSvc)
	s.agentHandler = api.NewAgentHandler(s.agentMgr, s.workspaceSvc)
	s.agentHandler.Authz = authz
	// Route review comments through the agentproxy chat session (not the PTY
	// AgentManager, which is idle during proxy-based chat) so "send to agent"
	// works while reviewing in focus mode.
	s.reviewSvc.SetAgentProxy(service.NewProxyShim(s.agentProxy))
	s.reviewHandler = api.NewReviewHandler(s.reviewSvc, s.workspaceSvc)
	s.reviewHandler.Authz = authz
	s.gitOpsHandler = api.NewGitOpsHandler(s.gitOpsSvc)
	s.gitOpsHandler.Authz = authz
	s.directoryHandler = api.NewDirectoryHandler(s.directorySvc)
	s.systemDepsHandler = api.NewSystemDepsHandler(s.systemDepsSvc, !s.cfg.Auth.Enabled)
	// Local-directory browser for the knowledge-base folder picker —
	// personal edition only (server runs on the user's own machine).
	s.fsHandler = api.NewFSHandler(!s.cfg.Auth.Enabled)
	s.agentProxyHandler = api.NewAgentProxyHandler(s.agentProxy, s.workspaceSvc)
	s.agentProxyHandler.Authz = authz
	s.quickActionHandler = api.NewQuickActionHandler(s.quickActionSvc)
	s.quickActionHandler.Authz = authz
	s.quickActionHandler.DB = db

	// Autohost 安全网: hidden-ref checkpoint service (refs/niuniu/<ws>/<issue>/<step>).
	// Shared by advance_issue (implement-column baseline snapshot), the floor gate
	// (checkpoint-on-pass + revert-to-last-passing on auto failure), and the
	// timeline/diff/revert query surface. See service/checkpoint.go.
	s.checkpointSvc = service.NewCheckpointService(store.Wrap(db), s.queries)

	// Workspace operations service and handler
	workspaceOpsSvc := service.NewWorkspaceOpsService(s.queries, s.workspaceSvc, s.kanbanSvc, s.eventBus)
	workspaceOpsSvc.SetExecEventService(execEventSvc)
	workspaceOpsSvc.SetCheckpointService(s.checkpointSvc)
	workspaceOpsSvc.SetGitIdentityService(s.gitIdentitySvc)
	// Completed workspaces addressed by a peer agent are restarted in place
	// (same workspace finishes its own work) rather than rejected.
	s.workspaceMessageSvc.SetReopener(workspaceOpsSvc)
	s.workspaceOpsHandler = api.NewWorkspaceOpsHandler(workspaceOpsSvc, s.workspaceSvc)
	s.workspaceOpsHandler.Authz = authz

	// Executable Epic execution engine (E4, mode A, event-driven). Subscribes
	// to workspace_completed events to advance waves. WorkspaceCreator is the
	// real WorkspaceService.
	s.epicExecSvc = service.NewEpicExecutionService(db, s.queries, s.kanbanSvc, s.workspaceSvc, s.eventBus)
	// Wire the agent proxy so each dispatched child workspace is kicked off with
	// the child issue's title + description (agent starts working autonomously).
	s.epicExecSvc.SetAgentProxy(service.NewProxyShim(s.agentProxy))
	// Wire the completer so an Epic-managed workspace whose agent finishes
	// (terminal autohost done) is auto-marked done and the epic advances.
	s.epicExecSvc.SetCompleter(workspaceOpsSvc)
	// Wire the merger so a completed CHILD workspace's worktree(s) are committed
	// and merged into the epic feature branch (epic/<id>) before the child is
	// marked done, so later waves build on the integrated result.
	s.epicExecSvc.SetMerger(workspaceOpsSvc)
	// Wire the review confirmer (spec §22.7/§23.1): an epic's review finishing asks the
	// user for one confirmation (产出 vs goal_condition 对账) before finalizing; only
	// the epic is gated — children silently complete and roll up to this review.
	s.epicExecSvc.SetReviewConfirmer(&epicReviewConfirmer{askUser: s.askUserService})
	// Auto-link any newly created workspace by its issue type (Epic -> orchestration
	// workspace; child -> kicked off). Triggered for both manual and automatic
	// creation since both go through WorkspaceService.Create.
	s.workspaceSvc.SetWorkspaceCreatedHook(s.epicExecSvc.OnWorkspaceCreated)
	// Epic 统一分支收口 (spec 2026-09-28 §2b): creations for epic-managed issues
	// (the epic itself or a child of one) delegate to the engine's
	// createWorkspaceForIssue so branches are always derived from epic/<id>
	// (client-selected branches ignored) and the scenario-b cascade (child
	// creation brings up the parent control workspace) runs. Both HTTP create
	// paths — POST /workspaces and POST /issues/{id}/workspace — converge on
	// WorkspaceService.Create, where the interception lives.
	s.workspaceSvc.SetEpicCreateDelegate(s.epicExecSvc.EpicCreateDelegate())
	// Wire the goal_condition suggester so ensureWorkspace can infer a goal for a
	// brand-new standalone workspace (advance_issue into an `instruct` column),
	// reusing the haiku suggest chain the AI-suggest endpoint uses.
	s.epicExecSvc.SetGoalSuggester(goalConditionSuggester{})
	// Routing livelock caps for advance_issue (spec §23.2): per-issue total-step and
	// per-column re-entry limits, overridable via env (default otherwise).
	s.epicExecSvc.SetRoutingLimitsFromEnv()
	// Execution-timeline recording (spec §23.7) for advance/abandon/terminal moves,
	// and the ask_user waiting-user-input projection (spec §19): the ask_user service
	// flips the linked issue's exec_status through the epic engine.
	s.epicExecSvc.SetExecEventService(execEventSvc)
	// Autohost 安全网: snapshot the worktree baseline when an issue enters the
	// implement column (advance_issue instruct branch).
	s.epicExecSvc.SetCheckpointService(s.checkpointSvc)
	s.askUserService.SetExecEventService(execEventSvc)
	s.askUserService.SetIssueExecProjector(s.epicExecSvc.ProjectIssueExecForWorkspace)
	// Orchestration cost guardrails (spec 2026-06-06 section 16): bound fan-out,
	// per-owner concurrent workspaces (queue over the cap), and per-chain cost.
	// The guard drains its queue back through the engine (StartQueuedWorkspace),
	// so wire the engine as the guard's starter and the guard onto the engine.
	orchGuard := service.NewOrchestrationGuard(s.queries, service.OrchestrationLimits{
		MaxBatchIssues:          s.cfg.Orchestration.MaxBatchIssues,
		MaxConcurrentWorkspaces: s.cfg.Orchestration.MaxConcurrentWorkspaces,
		ChainCostBudgetUSD:      s.cfg.Orchestration.ChainCostBudgetUSD,
		ChainCostWarnRatio:      s.cfg.Orchestration.ChainCostWarnRatio,
	})
	// Runtime-tunable limits (spec 2026-06-08): config values become the seeded
	// defaults; the server_settings store is the live source thereafter, so the
	// settings page can change limits without a restart.
	defBudget := int(s.cfg.Orchestration.ChainCostBudgetUSD)
	defWarnPct := int(math.Round(s.cfg.Orchestration.ChainCostWarnRatio * 100))
	orchSettings := service.NewOrchestrationSettings(
		s.serverSettingsSvc, defBudget,
		s.cfg.Orchestration.MaxConcurrentWorkspaces,
		s.cfg.Orchestration.MaxBatchIssues, defWarnPct,
	)
	seedCtx := context.Background()
	_ = s.serverSettingsSvc.SeedIfAbsent(seedCtx, service.KeyOrchBudgetUSD, strconv.Itoa(defBudget))
	_ = s.serverSettingsSvc.SeedIfAbsent(seedCtx, service.KeyOrchMaxConcurrent, strconv.Itoa(s.cfg.Orchestration.MaxConcurrentWorkspaces))
	_ = s.serverSettingsSvc.SeedIfAbsent(seedCtx, service.KeyOrchMaxBatch, strconv.Itoa(s.cfg.Orchestration.MaxBatchIssues))
	_ = s.serverSettingsSvc.SeedIfAbsent(seedCtx, service.KeyOrchWarnPct, strconv.Itoa(defWarnPct))
	orchGuard.SetSettings(orchSettings)
	orchGuard.SetStarter(s.epicExecSvc)
	// Safety-net drain: completion events start queued workspaces immediately,
	// but an entry enqueued when nothing was left to complete (all agents
	// already finished) had no later event to revisit it and stayed queued
	// forever. The sweep re-checks every owner on an interval.
	orchGuard.StartQueueSweeper(context.Background(), service.DefaultQueueSweepInterval)
	s.epicExecSvc.SetGuard(orchGuard)
	s.kanbanSvc.SetMaxBatchIssues(s.cfg.Orchestration.MaxBatchIssues)
	s.kanbanSvc.SetOrchestrationSettings(orchSettings)
	s.epicExecSvc.Start()
	s.epicExecHandler = api.NewEpicExecutionHandler(s.epicExecSvc, s.kanbanSvc)
	s.epicExecHandler.Authz = authz
	// Autohost 安全网: checkpoint timeline / diff / revert handler (REST + MCP).
	s.checkpointHandler = api.NewCheckpointHandler(s.checkpointSvc, s.kanbanSvc, s.queries)
	s.checkpointHandler.Authz = authz
	// 视频创作 P3: video-product thin API over <ws>/video-project/ (plan §4).
	// Dispatch reuses the epic engine's RequestChanges service path, so the
	// engine must already be wired (it is, above).
	videoProjectSvc := service.NewVideoProjectService(s.queries, s.cfg.DataDir)
	videoProjectSvc.SetChangeDispatcher(s.epicExecSvc)
	s.videoProjectHandler = api.NewVideoProjectHandler(videoProjectSvc)
	s.videoProjectHandler.Authz = authz
	// 建 issue 即起编排 (spec §13 stage 8): the creator path (CreateIssue) auto-starts
	// orchestration when a card lands directly in an `instruct` column. epicExecSvc is
	// fully wired by here (Start() called above).
	s.kanbanHandler.Orchestrator = s.epicExecSvc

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
	s.workspaceTaskHandler = &api.WorkspaceTaskHandler{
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
	s.attachmentHandler = api.NewAttachmentHandler(s.queries, s.workspaceSvc)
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

	// Harness service, pipeline runner, and handler
	s.harnessSvc = service.NewHarnessService(s.queries, authz)
	if err := s.harnessSvc.SeedDefaults(context.Background()); err != nil {
		slog.Warn("seed harness defaults failed", "error", err)
	}
	// 阶段8 §23.6: mark the build/test-class default floor specs as code_probe_only so
	// the floor gate auto-N/As them for a no-code-diff (doc/research) issue. Runs every
	// boot after SeedDefaults (idempotent UPDATE by category+name) so it covers both a
	// fresh install (specs just seeded) and an upgrade. code_probe_only is migrate-only
	// (not in sqlc), so this is anchored raw SQL on the driver-aware *store.DB.
	// harness_specs is a single GLOBAL library (no owner_type/owner_id columns —
	// see owner_schema.go), so the UPDATE must not filter on owner columns.
	if _, err := store.Wrap(db).ExecContext(context.Background(),
		`UPDATE harness_specs SET code_probe_only = 1
		 WHERE category = 'quality'
		   AND name IN ('build-test-pass', 'test-coverage')`); err != nil {
		slog.Warn("mark code-class floor specs failed", "error", err)
	}
	s.workspaceSvc.SetHarnessService(s.harnessSvc)
	s.workspaceSvc.SetRepositoryService(s.repositorySvc)
	s.workspaceSvc.SetAgentProxy(s.agentProxy)

	// GateSpecExecutor adapter: wraps harness.CheckRunner so the column-native
	// gates (exit gate / floor gate) can call the existing spec infrastructure.
	gateExec := service.NewCheckRunnerExec(s.harnessSvc.CheckRunner(), s.queries)

	// Column-native floor gate (stage 4, spec §22): run the project's
	// applicability='always' specs at the single completion choke point
	// (RequestWorkspaceCompletion). Reuses the same spec executor as the template
	// gate; raw db for the applicability + floor_retry_count reads (not in sqlc).
	// FloorRetryKicker (autohost re-engage on auto failure) is left nil for now —
	// auto floor-gate failures escalate to attention instead of self-fixing, which
	// is still deadlock-free (§22.3). RecoverFloorGates收口 any gate left mid-flight
	// by a crash before serving begins.
	workspaceOpsSvc.SetFloorGateDeps(db, gateExec, nil, 0)
	workspaceOpsSvc.RecoverFloorGates(context.Background())

	// RunService: the column-move main road (spec §4.2). Event bus is the
	// project's hub so board moves emit via SSE for the SPA.
	runSvc := service.NewRunService(db, s.queries, s.eventBus)

	// Wire RunService into KanbanService so MoveIssue delegates to
	// MoveIssueRunAware (the keystone column-move path).
	s.kanbanSvc.WithRunService(runSvc)
	// Wire epicExecSvc as the drag-into-instruct dispatcher: a human drag that
	// lands an issue in an instruct-primitive column auto-starts the workspace
	// and sends the column instruction (spec §3/§6 stage 3).
	runSvc.WithInstructDispatcher(s.epicExecSvc)
	// Wire the column-native exit gate: leaving a column that binds if_routed gate
	// specs runs them against the issue's workspace (issue-bound, reuses floor_gate).
	runSvc.WithExitGateDispatcher(workspaceOpsSvc)
	// Wire the issue-activity recorder so every cross-column move (human drag or
	// AI advance_issue / abandon_issue) lands a "moved" entry on the issue timeline.
	runSvc.WithActivityService(s.issueActivitySvc)

	// Automatic project-memory maintenance: an hourly scheduler runs, per project
	// whose schedule is due, an agent task that creates a "记忆库整理" issue, moves it
	// into the project's executor column (auto-running a workspace that fixes the
	// memory library via niuniu-mcp), then logs the run and cleans up. The feature
	// is OFF by default (empty projects.memory_sweep_cron); users opt in per project
	// or trigger a single run from project settings. Wired here so the board's
	// run-aware MoveIssue (set just above) is in place. Repo-less projects are
	// skipped (memory_orchestrator.go).
	s.memoryMaintBoard = service.NewMemoryMaintBoard(s.kanbanSvc, s.workspaceSvc, s.queries, s.epicExecSvc)
	s.memorySvc.StartMemoryMaintenanceScheduler(context.Background(), s.memoryMaintBoard)
	s.memoryHandler.WithMaintBoard(s.memoryMaintBoard) // enables the manual "run once" trigger

	// Start the per-project workspace auto-cleanup sweeper (see construction above).
	s.cleanupSvc.StartCleanupScheduler(context.Background())
	s.harnessHandler = &api.HarnessHandler{
		Svc:          s.harnessSvc,
		Registry:     s.agentRegistry,
		Proxy:        s.agentProxy,
		Q:            s.queries,
		DB:           db,
		WorkspaceSvc: s.workspaceSvc,
		MCPWriter:    s.mcpGenerator,
		Authz:        authz,
	}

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
	s.adminSettingsHandler = api.NewAdminSettingsHandler(s.serverSettingsSvc, orchGuard)
	s.licenseHandler = api.NewLicenseHandler(s.licenseSvc)
	s.consentHandler = api.NewConsentHandler(s.consentSvc)

	// 工作空间分享（团队版 feature；个人版被 NopGate 关死）。unlock cookie 的
	// HMAC 密钥从 authSecret 派生（server 级已有随机源，无需另存）。
	secret := sha256.Sum256([]byte("niuniu-share-unlock:" + authSecret))
	s.workspaceShareSvc = service.NewWorkspaceShareService(s.queries, s.serverSettingsSvc, secret[:])
	s.workspaceShareHandler = api.NewWorkspaceShareHandler(s.workspaceShareSvc, authz)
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
	s.agentProxy.SetWorkspaceAlertResolver(s.workspaceSvc)

	// Queue handler — broadcast via SessionHub so events reach frontend /ws/sse
	hub := s.agentProxy.GetHub()
	s.queueHandler = api.NewQueueHandler(s.queries, db, s.notifyHub, func(workspaceID int64, eventType, content string) {
		hub.Broadcast(workspaceID, event.NewOutputEvent(eventType, content, "", "system", workspaceID))
	}, s.workspaceSvc)
	s.queueHandler.Authz = authz

	// Schedule handler and scheduler service
	s.scheduleHandler = api.NewScheduleHandler(s.queries, s.workspaceSvc)
	s.scheduleHandler.Authz = authz
	s.scheduleHandler.SetDB(db)
	s.scheduler = scheduler.New(s.queries, s.agentProxy)
	s.scheduler.SetNotifyHub(s.notifyHub)
	s.scheduler.SetDB(db)
	// Pre-flight harness gate: on_schedule specs run against the workspace
	// before the agent session starts. See docs/architecture/workspace-model.md.
	s.scheduler.SetHarnessGate(s.harnessSvc)
	s.scheduler.SetLicenseGate(func() bool { return s.licenseSvc.AllowRun() })
	s.scheduleHandler.SetOnChanged(func(scheduleID int64, deleted bool) {
		s.scheduler.OnScheduleChanged(context.Background(), scheduleID, deleted)
	})
	s.scheduleHandler.SetTriggerNow(s.scheduler.TriggerNow)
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
		msg, err := s.queries.GetAgentMessage(ctx, userMsgId)
		if err != nil {
			slog.Error("rollback: get user message", "error", err, "workspaceID", workspaceID)
			return
		}
		// Idempotent check
		retryCount, err := s.queries.HasRetryItem(ctx, workspaceID)
		if err == nil && retryCount > 0 {
			return
		}
		minPos, _ := s.queries.GetMinQueuePosition(ctx, workspaceID)
		_, err = s.queries.CreateQueueItem(ctx, store.CreateQueueItemParams{
			WorkspaceID: workspaceID,
			Content:     msg.Content,
			Position:    minPos - 1000,
			Source:      "retry",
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
		s.projectSvc, s.workspaceSvc, s.repositorySvc, s.orgSvc, authz)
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
	s.extSourceHandler = api.NewExternalSourceHandler(s.extSourceSvc, authz)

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
	s.mcpGateway = service.NewMCPGateway(s.queries, providerSvc, s.extCredSvc, proxySvc.HTTPClient())
	s.seedOpsProviders(context.Background())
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
	if s.opsBotHandler != nil {
		s.opsBotHandler.CredLinks = s.credOnboardingSvc
	}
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
	// Ops Bot conversational setup (Epic #788, design §13): the IM bot gets first
	// refusal on inbound text for "接入 <渠道>", /bots, /budget and friends.
	// The domain services come from initOpsBot; onboarding shares that instance
	// so /approvals and the kill switch see the same state machine.
	s.opsOnboarding = opsbot.NewOnboarding(s.opsBotSvc)
	s.opsOnboarding.Approvals = s.opsApproval
	s.opsOnboarding.Risk = s.opsRisk
	s.opsOnboarding.Provisioner = s.opsProvisioner
	s.opsOnboarding.Generator = &opsbot.PackDraftGenerator{Generator: s.opsPackGenerator}
	s.opsOnboarding.InstallPacks = func(ctx context.Context, ownerType string, ownerID int64) error {
		return packs.InstallBuiltins(s.opsPackRegistry, ownerType, ownerID)
	}
	s.imbotSvc.SetOpsOnboarding(s.opsOnboarding)

	// Chat → Ops Bot routing and approval cards (design §10, §13.4): the IM
	// service already owns the channel adapters, so it renders/sends the
	// notification templates and drives the approval state machine on a tap.
	// Notification is best-effort by contract: NotifyOpsApproval logs failures.
	s.imbotSvc.SetOpsApproval(s.opsApproval)
	s.imbotSvc.SetOpsNotifier(&opsbot.Notifier{})
	// Risk alerts (kill switch, login expiry, throttling) reach the bot's bound
	// chats through the same best-effort path as budget alerts.
	s.opsRisk.Notify = func(ctx context.Context, botID int64, reason string) error {
		s.imbotSvc.NotifyOpsRisk(ctx, botID, reason)
		return nil
	}
	// Credential reader, browser re-login notifier, director messenger, the
	// real login probe behind /resume, and the approved-reply dispatcher.
	s.wireOpsLate()
	s.opsApproval.OnCreated = func(ctx context.Context, req opsbot.ApprovalRequest) error {
		s.imbotSvc.NotifyOpsApproval(ctx, req)
		return nil
	}
	// The budget pause already broadcasts to the station-in hub; mirror it to the
	// bot's bound chats as a risk alert (best-effort, never changes the verdict).
	if prevNotify := s.opsBudget.Notify; prevNotify != nil {
		s.opsBudget.Notify = func(ctx context.Context, botID int64, reason string) error {
			err := prevNotify(ctx, botID, reason)
			s.imbotSvc.NotifyOpsRisk(ctx, botID, reason)
			return err
		}
	}
	// Rollback switch for the per-chat agent_mode → intake_mode migration (§7.1).
	s.imbotSvc.SetIntakeLegacyChatMode(s.cfg.Intake.LegacyChatMode)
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
	imbotDispatch := service.NewDispatchService(s.kanbanSvc, s.workspaceSvc, s.queries, service.NewPlanRouter())
	s.imbotSvc.SetInbound(imbotDispatch, s.agentProxy, s.permService)
	// The calibration queue's accept path reuses the IM executor, so a pending
	// decision creates (or resumes) the same task an automatic accept would.
	s.intakeSvc.SetAcceptor(s.imbotSvc)

	// GitHub Source adapter (Epic #755 / design §6.10): poll bound repos,
	// normalize events, and run them through the same Intake pipeline. Polling is
	// outbound only, so the personal edition needs no public webhook endpoint.
	s.githubSourceSvc = service.NewGithubSourceService(db, s.queries, s.extCredSvc)
	s.githubSourceSvc.SetInbound(imbotDispatch, s.agentProxy)
	s.intakeHandler.Github = s.githubSourceSvc
	// Outbound half: a finished turn in a workspace bound to a PR/issue thread
	// is posted back as a comment. Guarded by the owner's github write grant and
	// idempotent per turn (see github_reply.go).
	s.githubReplySvc = service.NewGithubReplyDispatcher(s.eventBus, s.githubSourceSvc)
	s.githubReplySvc.Start()
	if cfg.Intake.GitHubPollCron != "" {
		s.scheduler.RegisterGitHubPoll(cfg.Intake.GitHubPollCron, s.githubSourceSvc.RunOnce)
	}
	// Email Source, IMAP transport (design §6.2): the personal edition polls a
	// bound mailbox read-only (BODY.PEEK[], never \Seen, never delete). Its
	// cursor is UIDVALIDITY + UID, so the poller resumes where it stopped.
	s.emailSourceSvc = service.NewEmailSourceService(db, s.queries, s.extCredSvc)
	s.emailSourceSvc.SetInbound(imbotDispatch, s.agentProxy)
	s.emailSourceSvc.SetDeliveryHealth(deliveryHealth)
	if cfg.Intake.EmailPollCron != "" {
		s.scheduler.RegisterEmailPoll(cfg.Intake.EmailPollCron, s.emailSourceSvc.RunOnce)
	}
	// Team-edition inbound Sources (design §6.10): GitHub webhook plus the
	// email/generic webhook adapters. They normalize to the same Trigger shape
	// and run through the same Intake pipeline as polling, so dedupe, actor
	// scope, the daily cap and audit are identical.
	s.webhookSourceSvc = service.NewWebhookSourceService(db, s.queries, s.extCredSvc)
	s.webhookSourceSvc.SetInbound(imbotDispatch, s.agentProxy)
	s.webhookSourceSvc.SetDeliveryHealth(deliveryHealth)
	s.intakeWebhookHandler = api.NewIntegrationWebhookHandler(s.webhookSourceSvc)
	// Binding management (design §10.1): ci/email/webhook share one service.
	// PollNow reuses the IMAP poller wired just above; without it the poll
	// endpoint reports "poller not wired" instead of pretending to poll.
	s.intakeSourceSvc = service.NewIntakeSourceService(db, s.queries, s.extCredSvc, authz, s.credUsagePolicySvc)
	s.intakeSourceSvc.SetEmailPoller(s.emailSourceSvc)
	s.intakeSourceSvc.SetDeliveryHealth(deliveryHealth)
	s.intakeHandler.Sources = s.intakeSourceSvc
	// Mission control renders the per-binding delivery health group.
	s.missionControlSvc.SetIntakeSources(s.intakeSourceSvc)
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
	// Wire the AI-onboarding dispatch + deliverer (T3): the same DispatchService
	// and AgentProxy that the inbound IM pipeline uses, so StartOnboarding creates a
	// real issue+workspace and delivers the kickoff prompt through the same path.
	s.imbotHandler.SetDispatch(imbotDispatch)
	s.imbotHandler.SetDeliverer(s.agentProxy)
	s.imbotDispatcher = service.NewIMBotDispatcher(s.eventBus, s.queries, s.imbotSvc, imbotAdapters)
	// Agent employee (issue #664): the proactive half. Observation recording is
	// inline in the inbound pipeline; this loop periodically reads what an
	// observe-mode chat has been saying and either speaks up or starts a task on
	// its own. Inert for any chat that has not opted into observe mode.
	//
	// Analysis runs in a RESIDENT per-project workspace agent rather than a one-shot
	// `claude -p`: the one-shot helper is capped at 60s (shared with quick probes
	// that should fail fast), which real analysis routinely exceeded — the observed
	// failure was "one-shot call timed out". A resident agent also has a filesystem,
	// the project's MCP servers/data sources, and its own notes, so it can keep
	// track of commitments across sweeps instead of restarting blank each time.
	// The one-shot analyzer stays wired as the fallback for when no workspace can
	// be provisioned at all.
	s.imbotEmployee = service.NewIMBotEmployee(s.imbotSvc, s.queries,
		service.NewWorkspaceEmployeeAnalyzer(
			s.queries, imbotDispatch, s.agentProxy, service.NewEmployeeAnalyzer(s.queries)))
	// Message-driven analysis: each recorded observation nudges the employee, so
	// analysis follows the conversation instead of a fixed clock.
	s.imbotSvc.SetEmployee(s.imbotEmployee)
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
	s.imbotEmployee.Start()

	s.setupRoutes()
	return s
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
	if s.relaySvc != nil {
		s.relaySvc.Stop()
	}
	if s.scheduler != nil {
		s.scheduler.Stop()
	}
	if s.imbotDispatcher != nil {
		s.imbotDispatcher.Stop()
	}
	if s.opsDispatcher != nil {
		s.opsDispatcher.Stop()
	}
	if s.opsScheduler != nil {
		s.opsScheduler.Stop()
	}
	if s.githubReplySvc != nil {
		s.githubReplySvc.Stop()
	}
	if s.imbotEmployee != nil {
		s.imbotEmployee.Stop()
	}
	if s.imbotConnMgr != nil {
		s.imbotConnMgr.Stop()
	}
	if s.epicExecSvc != nil {
		s.epicExecSvc.Stop()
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
func (s *Server) Engine() *gin.Engine {
	return s.engine
}

// goalConditionSuggester adapts the Claude-account-resolved haiku suggest chain to
// service.GoalConditionSuggester (used by ensureWorkspace, AI-native board stage 3).
// It resolves the caller's CLAUDE_CONFIG_DIR so the inference subprocess inherits
// the same auth niuniu's workspace agents use — the same path as the AI-suggest
// REST endpoint (api/kanban.go SuggestGoalCondition).
type goalConditionSuggester struct{}

func (g goalConditionSuggester) Suggest(ctx context.Context, userID int64, title, description string) (string, error) {
	_ = userID
	return agentproxy.SuggestGoalCondition(ctx, title, description, "")
}

func (g goalConditionSuggester) Classify(ctx context.Context, userID int64, title, description string) (*service.GoalAssessment, error) {
	_ = userID
	a, err := agentproxy.ClassifyIssueForKickoff(ctx, title, description, "")
	if err != nil {
		return nil, err
	}
	return &service.GoalAssessment{Actionable: a.Actionable, Reason: a.Reason, GoalCondition: a.GoalCondition}, nil
}

// --- Ops Bot wiring (design 2026-11-06 §12) ---

// initOpsBot builds the Ops Bot domain services and their provisioning
// adapters. Called once from New, after the kanban/workspace services exist.
func (s *Server) initOpsBot(authz *service.Authz) {
	registry := &packs.Registry{DataDir: s.cfg.DataDir}
	// Conversational Pack generation (design §5.5): OpenAPI documents go
	// through the SSRF-guarded fetcher, and generated browser recipes are
	// sandbox-tested against local fixtures before they can be published.
	packGenerator := &packs.Generator{
		Registry:      registry,
		Fetch:         service.FetchOpenAPIDocument,
		DraftContract: s.draftOpsPackProviderContract,
		RecipeTester: func(ctx context.Context, root string, recipe packs.Recipe, values map[string]string) error {
			return (&browser.Sandbox{Root: root, Values: values}).Run(ctx, recipe, nil)
		},
	}
	svc := opsbot.NewService(s.queries, registry)
	svc.Writes = opsProviderWrites{s: s}
	approval := opsbot.NewApproval(store.Wrap(s.db), opsbot.ApprovalPolicy{})
	svc.Approve = approval

	budget := &opsbot.Budget{}
	budget.Sum = func(ctx context.Context, epicIssueID int64, from, to time.Time) (float64, error) {
		return s.queries.SumOpsAccountCost(ctx, store.SumOpsAccountCostParams{
			ParentIssueID: sql.NullInt64{Int64: epicIssueID, Valid: epicIssueID > 0},
			CreatedAt:     from,
			CreatedAt_2:   to,
		})
	}
	budget.Breakdown = func(ctx context.Context, epicIssueID int64, from, to time.Time) ([]opsbot.UsageItem, error) {
		return opsCostBreakdown(ctx, store.Wrap(s.db), epicIssueID, from, to)
	}
	budget.Limit = func(ctx context.Context, botID int64) (float64, string, error) {
		bot, err := svc.Get(ctx, botID)
		if err != nil {
			return 0, "", err
		}
		cfg := opsBudgetConfig(bot.BudgetJson)
		limit, _ := cfg["monthly_limit"].(float64)
		currency, _ := cfg["currency"].(string)
		return limit, currency, nil
	}
	budget.SaveLimit = func(ctx context.Context, botID int64, limit float64, currency string) error {
		return s.updateOpsBudget(ctx, svc, botID, func(cfg map[string]any) {
			cfg["monthly_limit"] = limit
			cfg["currency"] = currency
		})
	}
	budget.Pause = func(ctx context.Context, botID int64) error {
		if err := s.updateOpsBudget(ctx, svc, botID, func(cfg map[string]any) {
			cfg["paused_reason"] = "budget"
		}); err != nil {
			return err
		}
		_, err := svc.SetStatus(ctx, botID, opsbot.StatusPaused)
		return err
	}
	// Resume only clears a pause this service caused. A manual pause has no
	// paused_reason marker and is left untouched.
	budget.Resume = func(ctx context.Context, botID int64) error {
		bot, err := svc.Get(ctx, botID)
		if err != nil {
			return err
		}
		cfg := opsBudgetConfig(bot.BudgetJson)
		if cfg["paused_reason"] != "budget" {
			return nil
		}
		if err := s.updateOpsBudget(ctx, svc, botID, func(cfg map[string]any) {
			delete(cfg, "paused_reason")
		}); err != nil {
			return err
		}
		if bot.Status == opsbot.StatusPaused {
			_, err = svc.SetStatus(ctx, botID, opsbot.StatusActive)
		}
		return err
	}
	budget.Notify = func(ctx context.Context, botID int64, reason string) error {
		bot, err := svc.Get(ctx, botID)
		if err != nil {
			return err
		}
		s.notifyHub.Broadcast(notify.Notification{
			Topic:     "opsbot",
			Action:    "budget_exceeded",
			ID:        botID,
			OwnerType: bot.OwnerType,
			OwnerID:   bot.OwnerID,
			Extra: map[string]any{
				"bot_id": botID,
				"reason": reason,
			},
		})
		return nil
	}

	provisioner := &opsbot.Provisioner{
		Issues:           opsIssueCreator{kanban: s.kanbanSvc},
		Workspaces:       opsWorkspaceCreator{workspaces: s.workspaceSvc},
		Columns:          opsColumnResolver{q: s.queries},
		Bots:             s.queries,
		DeleteIssues:     opsIssueDeleter{kanban: s.kanbanSvc},
		DeleteWorkspaces: opsWorkspaceDeleter{workspaces: s.workspaceSvc},
	}

	// Risk is the account kill switch and signal evaluator. The IM notifier is
	// attached once imbotSvc exists; the session backend is shared with the
	// browser worker's ops_browser_sessions rows.
	risk := &opsbot.Risk{
		Bots:        svc,
		Approvals:   approval,
		Engagements: s.queries,
		Sessions:    browser.NewSessionManager(s.queries, s.cfg.DataDir),
	}

	s.opsPackRegistry = registry
	s.opsPackGenerator = packGenerator
	s.opsBotSvc = svc
	s.opsApproval = approval
	s.opsBudget = budget
	s.opsRisk = risk
	s.opsProvisioner = provisioner
	s.opsBotHandler = &api.OpsBotHandler{
		Svc:       svc,
		Provision: provisioner,
		Approval:  approval,
		Budget:    budget,
		Risk:      risk,
		Packs:     registry,
		Authz:     authz,
		Queries:   s.queries,
		DB:        s.db,
		DataDir:   s.cfg.DataDir,
	}

	// The runnable half: adapter resolver, publisher, engagement + dispatcher,
	// metrics and the director/calendar/review services.
	s.initOpsRuntime(svc, approval, budget, registry)
}

// draftOpsPackProviderContract feeds a Pack generator's OpenAPI contract into
// the existing integration draft pipeline. It never publishes: the user still
// confirms the provider draft in the integration card. A nil pipeline (early
// boot, tests without integrations) simply skips the draft.
func (s *Server) draftOpsPackProviderContract(ctx context.Context, owner packs.Owner, draft packs.ProviderContractDraft, sourceName, sourceURL string) (int64, error) {
	if s.integrationDraftSvc == nil {
		return 0, nil
	}
	raw, err := json.Marshal(draft)
	if err != nil {
		return 0, err
	}
	var contract service.ProviderContract
	if err := json.Unmarshal(raw, &contract); err != nil {
		return 0, err
	}

	ref := strings.TrimSpace(sourceURL)
	if ref == "" {
		ref = strings.TrimSpace(sourceName)
	}
	host := ""
	if u, err := url.Parse(contract.BaseURL); err == nil {
		host = u.Hostname()
	}
	docOps := make([]service.OperationKey, 0, len(contract.Operations))
	for _, op := range contract.Operations {
		docOps = append(docOps, service.OperationKey{Method: op.Method, Path: op.Path})
	}
	createdBy := int64(0)
	if owner.Type == "user" {
		createdBy = owner.ID
	}

	view, err := s.integrationDraftSvc.CreateDraft(ctx, service.CreateDraftInput{
		OwnerType:     owner.Type,
		OwnerID:       owner.ID,
		CreatedBy:     createdBy,
		Kind:          service.DraftKindProvider,
		TargetName:    draft.Provider,
		AgentAuthored: true,
		Provider: &service.ProviderDraftPayload{
			Label:      draft.Provider,
			BaseURL:    contract.BaseURL,
			Contract:   &contract,
			OpenAPIURL: sourceURL,
			// Reads only; enabling writes stays the user's explicit act.
			WriteEnabled: false,
		},
		Origin:  service.NewUntrustedOrigin(service.UntrustedKindOpenAPI, ref),
		DocOps:  docOps,
		DocHost: host,
	})
	if err != nil {
		return 0, err
	}
	return view.ID, nil
}

// opsBudgetConfig decodes a bot's budget_json, preserving unknown keys.
func opsBudgetConfig(raw string) map[string]any {
	cfg := map[string]any{}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	return cfg
}

func (s *Server) updateOpsBudget(ctx context.Context, svc *opsbot.Service, botID int64, mutate func(map[string]any)) error {
	bot, err := svc.Get(ctx, botID)
	if err != nil {
		return err
	}
	cfg := opsBudgetConfig(bot.BudgetJson)
	mutate(cfg)
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	body := string(raw)
	_, err = svc.UpdateConfig(ctx, botID, opsbot.ConfigPatch{BudgetJSON: &body})
	return err
}

// opsIssueCreator adapts *service.KanbanService to opsbot.IssueCreator.
type opsIssueCreator struct{ kanban *service.KanbanService }

func (a opsIssueCreator) CreateEpic(ctx context.Context, columnID int64, title, description string, byUserID int64) (int64, error) {
	issue, err := a.kanban.CreateIssue(ctx, columnID, title, description, 1, 0,
		"", "", "", 0, nil, "epic", 0, nil, nil, byUserID)
	if err != nil {
		return 0, err
	}
	return issue.ID, nil
}

type opsIssueDeleter struct{ kanban *service.KanbanService }

func (d opsIssueDeleter) DeleteIssue(ctx context.Context, issueID int64) error {
	return d.kanban.DeleteIssue(ctx, issueID)
}

type opsColumnResolver struct{ q *store.Queries }

func (r opsColumnResolver) FirstColumn(ctx context.Context, projectID int64) (int64, error) {
	columns, err := r.q.ListColumnsByProject(ctx, projectID)
	if err != nil {
		return 0, err
	}
	if len(columns) == 0 {
		return 0, fmt.Errorf("project %d has no columns", projectID)
	}
	return columns[0].ID, nil
}

type opsWorkspaceCreator struct{ workspaces *service.WorkspaceService }

func (w opsWorkspaceCreator) CreateControl(ctx context.Context, issueID int64, ownerType string, ownerID, createdBy int64) (int64, error) {
	created := createdBy
	result, err := w.workspaces.Create(ctx, service.CreateWorkspaceInput{
		IssueID:   &issueID,
		Name:      fmt.Sprintf("Ops Bot %d", issueID),
		OwnerType: ownerType,
		OwnerID:   ownerID,
		CreatedBy: &created,
		NoRepo:    true,
	})
	if err != nil {
		return 0, err
	}
	return result.Workspace.ID, nil
}

type opsWorkspaceDeleter struct{ workspaces *service.WorkspaceService }

func (d opsWorkspaceDeleter) DeleteWorkspace(ctx context.Context, workspaceID int64) error {
	return d.workspaces.Delete(ctx, workspaceID)
}
