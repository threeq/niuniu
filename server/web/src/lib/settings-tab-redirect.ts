// Bot discussion groups moved from Settings onto the conversation page.
// Old ?tab=bot-groups links redirect to /workspaces instead of falling back
// to the general tab.
export function isLegacyBotGroupsTab(tab: string | undefined): boolean {
  return tab === 'bot-groups';
}
