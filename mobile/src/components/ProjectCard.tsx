import React from 'react';
import { View, Text, Pressable, StyleSheet } from 'react-native';
import Ionicons from '@expo/vector-icons/Ionicons';
import { useThemeColors } from '../theme/useTheme';
import { spacing, radius } from '../theme/tokens';
import { Card } from './Card';
import { summarizeWsStats } from '../utils/projectCardHelpers';
import type { Project } from '../api/types';

interface ProjectCardProps {
  project: Project;
  onPress?: () => void;
}

export function ProjectCard({ project, onPress }: ProjectCardProps) {
  const colors = useThemeColors();
  const ws = summarizeWsStats(project.ws_stats);

  return (
    <Pressable onPress={onPress}>
      <Card>
        <View style={styles.row1}>
          <Text style={[styles.name, { color: colors.text.primary }]} numberOfLines={1}>
            {project.name}
          </Text>
          {project.status ? (
            <Text style={[styles.statusText, { color: colors.text.tertiary }]}>
              {project.status}
            </Text>
          ) : null}
        </View>

        {project.description ? (
          <Text
            style={[styles.description, { color: colors.text.secondary }]}
            numberOfLines={2}
          >
            {project.description}
          </Text>
        ) : null}

        {/* Session highlights — only renders when at least one session under
            this project needs attention / review / is running. */}
        {ws.hasAny ? (
          <View style={[styles.wsRow, { borderTopColor: colors.border.subtle }]}>
            {ws.attention > 0 && (
              <View style={styles.wsItem}>
                <Ionicons name="alert-circle" size={13} color={colors.status.error} />
                <Text style={[styles.wsCount, { color: colors.status.error }]}>{ws.attention}</Text>
                <Text style={[styles.wsLabel, { color: colors.status.error }]}>需关注</Text>
              </View>
            )}
            {ws.needsReview > 0 && (
              <View style={styles.wsItem}>
                <Ionicons name="eye-outline" size={13} color={colors.status.warning} />
                <Text style={[styles.wsCount, { color: colors.status.warning }]}>{ws.needsReview}</Text>
                <Text style={[styles.wsLabel, { color: colors.status.warning }]}>待审核</Text>
              </View>
            )}
            {ws.running > 0 && (
              <View style={styles.wsItem}>
                <Ionicons name="play-circle-outline" size={13} color={colors.status.success} />
                <Text style={[styles.wsCount, { color: colors.status.success }]}>{ws.running}</Text>
                <Text style={[styles.wsLabel, { color: colors.status.success }]}>运行中</Text>
              </View>
            )}
          </View>
        ) : null}
      </Card>
    </Pressable>
  );
}

const styles = StyleSheet.create({
  row1: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: spacing.sm,
  },
  name: {
    flex: 1,
    fontSize: 16,
    fontWeight: '600',
    lineHeight: 21,
  },
  statusText: {
    fontSize: 12,
  },
  description: {
    fontSize: 13,
    lineHeight: 18,
    marginTop: spacing.xs,
  },
  wsRow: {
    flexDirection: 'row',
    gap: spacing.md,
    alignItems: 'center',
    marginTop: spacing.sm,
    paddingTop: spacing.sm,
    borderTopWidth: 1,
  },
  wsItem: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 3,
  },
  wsCount: {
    fontSize: 12,
    fontWeight: '600',
    fontVariant: ['tabular-nums'],
  },
  wsLabel: {
    fontSize: 11,
    fontWeight: '500',
  },
});
