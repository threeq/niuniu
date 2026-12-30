import React, { useCallback } from 'react';
import { SectionList, StyleSheet, View, type RefreshControlProps } from 'react-native';
import type { Session } from '../api/types';
import type { ProjectSection } from '../utils/groupSessions';
import { useExpandedSections } from '../hooks/useExpandedSections';
import { spacing } from '../theme/tokens';
import { ProjectGroupHeader } from './ProjectGroupHeader';
import { SessionCard } from './SessionCard';

interface GroupedSessionListProps {
  sections: ProjectSection[];
  isSearchActive: boolean;
  onSessionPress: (session: Session) => void;
  refreshControl?: React.ReactElement<RefreshControlProps>;
  ListHeaderComponent?: React.ReactElement | null;
  ListEmptyComponent?: React.ReactElement | null;
  ListFooterComponent?: React.ReactElement | null;
}

export function GroupedSessionList({
  sections,
  isSearchActive,
  onSessionPress,
  refreshControl,
  ListHeaderComponent,
  ListEmptyComponent,
  ListFooterComponent,
}: GroupedSessionListProps) {
  const { effectiveExpanded, toggle } = useExpandedSections(
    sections,
    isSearchActive,
  );

  const sectionListData = sections.map((s) => ({
    key: s.key,
    title: s.title,
    data: effectiveExpanded.has(s.key) ? s.sessions : [],
    section: s,
  }));

  const renderSectionHeader = useCallback(
    ({ section }: { section: typeof sectionListData[number] }) => {
      const sec = section.section as ProjectSection;
      return (
        <ProjectGroupHeader
          sectionKey={sec.key}
          title={sec.title}
          count={sec.sessions.length}
          stats={sec.stats}
          isExpanded={effectiveExpanded.has(sec.key)}
          onToggle={toggle}
        />
      );
    },
    [effectiveExpanded, toggle],
  );

  const renderItem = useCallback(
    ({ item }: { item: Session }) => (
      <View style={styles.cardWrap}>
        <SessionCard session={item} onPress={() => onSessionPress(item)} />
      </View>
    ),
    [onSessionPress],
  );

  return (
    <SectionList
      sections={sectionListData}
      keyExtractor={(item, index) => `${item.id}-${index}`}
      renderSectionHeader={renderSectionHeader}
      renderItem={renderItem}
      ItemSeparatorComponent={() => <View style={{ height: spacing.sm }} />}
      contentContainerStyle={styles.listContent}
      stickySectionHeadersEnabled={false}
      keyboardDismissMode="on-drag"
      showsVerticalScrollIndicator={false}
      refreshControl={refreshControl}
      ListHeaderComponent={ListHeaderComponent ?? null}
      ListEmptyComponent={sections.length === 0 ? (ListEmptyComponent ?? null) : null}
      ListFooterComponent={ListFooterComponent ?? null}
    />
  );
}

const styles = StyleSheet.create({
  listContent: {
    paddingBottom: spacing['3xl'],
  },
  cardWrap: {
    paddingHorizontal: spacing.lg,
  },
});
