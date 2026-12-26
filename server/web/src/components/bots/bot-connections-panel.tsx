import { BotImBindingsSection } from './bot-im-bindings-section';
import { BotConnectorGrantsSection } from './bot-connector-grants-section';
import { BotSkillsSection } from './bot-skills-section';

export function BotConnectionsPanel({ botId }: { botId: number | string }) {
  return (
    <div className="flex flex-col gap-6" data-testid="bot-connections-panel">
      <BotImBindingsSection botId={botId} />
      <BotConnectorGrantsSection botId={botId} />
      <BotSkillsSection botId={botId} />
    </div>
  );
}
