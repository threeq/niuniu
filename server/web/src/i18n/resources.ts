import zhCNAuth from './locales/zh-CN/auth.json'
import zhCNCommon from './locales/zh-CN/common.json'
import zhCNNav from './locales/zh-CN/nav.json'
import zhCNSettings from './locales/zh-CN/settings.json'
import zhCNWorkspaces from './locales/zh-CN/sessions.json'
import zhCNProjects from './locales/zh-CN/projects.json'
import zhCNRepositories from './locales/zh-CN/repositories.json'
import zhCNSchedules from './locales/zh-CN/schedules.json'
import zhCNOrgs from './locales/zh-CN/orgs.json'
import zhCNLogin from './locales/zh-CN/login.json'
import zhCNDialogs from './locales/zh-CN/dialogs.json'
import zhCNPresets from './locales/zh-CN/presets.json'
import zhCNWizard from './locales/zh-CN/wizard.json'
import zhCNScenes from './locales/zh-CN/scenes.json'
import zhCNData from './locales/zh-CN/data.json'
import zhCNDashboards from './locales/zh-CN/dashboards.json'
import zhCNKnowledge from './locales/zh-CN/knowledge.json'
import zhCNIntegrationConfirm from './locales/zh-CN/integrationConfirm.json'
import zhCNBots from './locales/zh-CN/bots.json'
import zhCNNodes from './locales/zh-CN/nodes.json'

import enAuth from './locales/en/auth.json'
import enCommon from './locales/en/common.json'
import enNav from './locales/en/nav.json'
import enSettings from './locales/en/settings.json'
import enWorkspaces from './locales/en/sessions.json'
import enProjects from './locales/en/projects.json'
import enRepositories from './locales/en/repositories.json'
import enSchedules from './locales/en/schedules.json'
import enOrgs from './locales/en/orgs.json'
import enLogin from './locales/en/login.json'
import enDialogs from './locales/en/dialogs.json'
import enPresets from './locales/en/presets.json'
import enWizard from './locales/en/wizard.json'
import enScenes from './locales/en/scenes.json'
import enData from './locales/en/data.json'
import enDashboards from './locales/en/dashboards.json'
import enKnowledge from './locales/en/knowledge.json'
import enIntegrationConfirm from './locales/en/integrationConfirm.json'
import enBots from './locales/en/bots.json'
import enNodes from './locales/en/nodes.json'

import zhTWAuth from './locales/zh-TW/auth.json'
import zhTWCommon from './locales/zh-TW/common.json'
import zhTWNav from './locales/zh-TW/nav.json'
import zhTWSettings from './locales/zh-TW/settings.json'
import zhTWWorkspaces from './locales/zh-TW/sessions.json'
import zhTWProjects from './locales/zh-TW/projects.json'
import zhTWRepositories from './locales/zh-TW/repositories.json'
import zhTWSchedules from './locales/zh-TW/schedules.json'
import zhTWOrgs from './locales/zh-TW/orgs.json'
import zhTWLogin from './locales/zh-TW/login.json'
import zhTWDialogs from './locales/zh-TW/dialogs.json'
import zhTWPresets from './locales/zh-TW/presets.json'
import zhTWWizard from './locales/zh-TW/wizard.json'
import zhTWScenes from './locales/zh-TW/scenes.json'
import zhTWData from './locales/zh-TW/data.json'
import zhTWDashboards from './locales/zh-TW/dashboards.json'
import zhTWKnowledge from './locales/zh-TW/knowledge.json'
import zhTWIntegrationConfirm from './locales/zh-TW/integrationConfirm.json'
import zhTWBots from './locales/zh-TW/bots.json'
import zhTWNodes from './locales/zh-TW/nodes.json'

export const resources = {
  'zh-CN': { auth: zhCNAuth, common: zhCNCommon, nav: zhCNNav, settings: zhCNSettings,
    sessions: zhCNWorkspaces, projects: zhCNProjects, repositories: zhCNRepositories,
    schedules: zhCNSchedules, orgs: zhCNOrgs, login: zhCNLogin, dialogs: zhCNDialogs,
   
    presets: zhCNPresets, wizard: zhCNWizard, scenes: zhCNScenes,
        data: zhCNData, dashboards: zhCNDashboards,
    knowledge: zhCNKnowledge, integrationConfirm: zhCNIntegrationConfirm, bots: zhCNBots, nodes: zhCNNodes },
  en: { auth: enAuth, common: enCommon, nav: enNav, settings: enSettings,
    sessions: enWorkspaces, projects: enProjects, repositories: enRepositories,
    schedules: enSchedules, orgs: enOrgs, login: enLogin, dialogs: enDialogs,
   
    presets: enPresets, wizard: enWizard, scenes: enScenes,
        data: enData, dashboards: enDashboards,
    knowledge: enKnowledge, integrationConfirm: enIntegrationConfirm, bots: enBots, nodes: enNodes },
  'zh-TW': { auth: zhTWAuth, common: zhTWCommon, nav: zhTWNav, settings: zhTWSettings,
    sessions: zhTWWorkspaces, projects: zhTWProjects, repositories: zhTWRepositories,
    schedules: zhTWSchedules, orgs: zhTWOrgs, login: zhTWLogin, dialogs: zhTWDialogs,
   
    presets: zhTWPresets, wizard: zhTWWizard, scenes: zhTWScenes,
        data: zhTWData, dashboards: zhTWDashboards,
    knowledge: zhTWKnowledge, integrationConfirm: zhTWIntegrationConfirm, bots: zhTWBots, nodes: zhTWNodes },
} as const

export const NAMESPACES = [
  'auth', 'common', 'nav', 'settings', 'sessions', 'projects',
  'repositories', 'schedules', 'orgs', 'login', 'dialogs',
  'presets', 'wizard', 'scenes', 'data', 'dashboards', 'knowledge',
  'integrationConfirm', 'bots', 'nodes',
] as const
export type Namespace = typeof NAMESPACES[number]
