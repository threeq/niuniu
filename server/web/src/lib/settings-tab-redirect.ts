// Bot discussion groups moved from Settings onto the conversation page.
// Old ?tab=bot-groups links redirect to /sessions instead of falling back
// to the general tab.
export function isLegacyBotGroupsTab(tab: string | undefined): boolean {
  return tab === 'bot-groups';
}
