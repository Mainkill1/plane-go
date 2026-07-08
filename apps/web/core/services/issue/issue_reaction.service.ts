/**
 * Copyright (c) 2023-present Plane Software, Inc. and contributors
 * SPDX-License-Identifier: AGPL-3.0-only
 * See the LICENSE file for details.
 */

import { API_BASE_URL } from "@plane/constants";
import { EIssueServiceType } from "@plane/types";
import type { TIssueCommentReaction, TIssueReaction, TIssueServiceType } from "@plane/types";
// services
import { APIService } from "@/services/api.service";
// types

type CompactIssueReaction = {
  id: string;
  issue?: string;
  issue_id?: string;
  actor?: string;
  actor_id?: string;
  reaction: string;
  display_name?: string;
};

type CompactCommentReaction = {
  id: string;
  workspace?: string;
  workspace_id?: string;
  project?: string;
  project_id?: string;
  comment?: string;
  comment_id?: string;
  actor?: string;
  actor_id?: string;
  reaction: string;
  created_at: Date;
  updated_at: Date;
  created_by?: string;
  updated_by?: string;
  display_name?: string;
};

export class IssueReactionService extends APIService {
  private serviceType: TIssueServiceType;

  constructor(serviceType: TIssueServiceType = EIssueServiceType.ISSUES) {
    super(API_BASE_URL);
    this.serviceType = serviceType;
  }

  private get useCompactWorkItemAPI() {
    return this.serviceType !== EIssueServiceType.EPICS;
  }

  private compactWorkItemPath(issueId: string) {
    return `/api/v2/work-items/${issueId}`;
  }

  private legacyIssueReactionPath(workspaceSlug: string, projectId: string, issueId: string) {
    return `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/reactions/`;
  }

  private legacyCommentReactionPath(workspaceSlug: string, projectId: string, commentId: string) {
    return `/api/workspaces/${workspaceSlug}/projects/${projectId}/comments/${commentId}/reactions/`;
  }

  private normalizeIssueReaction(reaction: CompactIssueReaction): TIssueReaction {
    return {
      id: reaction.id,
      issue: reaction.issue ?? reaction.issue_id ?? "",
      actor: reaction.actor ?? reaction.actor_id ?? "",
      reaction: reaction.reaction,
      display_name: reaction.display_name ?? "",
    };
  }

  private normalizeCommentReaction(reaction: CompactCommentReaction): TIssueCommentReaction {
    return {
      id: reaction.id,
      workspace: reaction.workspace ?? reaction.workspace_id ?? "",
      project: reaction.project ?? reaction.project_id ?? "",
      comment: reaction.comment ?? reaction.comment_id ?? "",
      actor: reaction.actor ?? reaction.actor_id ?? "",
      reaction: reaction.reaction,
      created_at: reaction.created_at,
      updated_at: reaction.updated_at,
      created_by: reaction.created_by ?? "",
      updated_by: reaction.updated_by ?? "",
      display_name: reaction.display_name ?? "",
    };
  }

  async createIssueReaction(
    workspaceSlug: string,
    projectId: string,
    issueId: string,
    data: Partial<TIssueReaction>
  ): Promise<any> {
    const endpoint = this.useCompactWorkItemAPI
      ? `${this.compactWorkItemPath(issueId)}/reactions`
      : this.legacyIssueReactionPath(workspaceSlug, projectId, issueId);

    return this.post(endpoint, data)
      .then((response) =>
        this.useCompactWorkItemAPI ? this.normalizeIssueReaction(response?.data) : response?.data
      )
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async listIssueReactions(workspaceSlug: string, projectId: string, issueId: string): Promise<TIssueReaction[]> {
    const endpoint = this.useCompactWorkItemAPI
      ? `${this.compactWorkItemPath(issueId)}/reactions`
      : this.legacyIssueReactionPath(workspaceSlug, projectId, issueId);

    return this.get(endpoint)
      .then((response) =>
        this.useCompactWorkItemAPI
          ? (response?.data?.items ?? []).map((reaction: CompactIssueReaction) =>
              this.normalizeIssueReaction(reaction)
            )
          : response?.data
      )
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async deleteIssueReaction(workspaceSlug: string, projectId: string, issueId: string, reaction: string): Promise<any> {
    const endpoint = this.useCompactWorkItemAPI
      ? `${this.compactWorkItemPath(issueId)}/reactions/${reaction}`
      : `${this.legacyIssueReactionPath(workspaceSlug, projectId, issueId)}${reaction}/`;

    return this.delete(endpoint)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async createIssueCommentReaction(
    workspaceSlug: string,
    projectId: string,
    commentId: string,
    data: Partial<TIssueCommentReaction>,
    issueId?: string
  ): Promise<any> {
    const endpoint =
      this.useCompactWorkItemAPI && issueId
        ? `${this.compactWorkItemPath(issueId)}/comments/${commentId}/reactions`
        : this.legacyCommentReactionPath(workspaceSlug, projectId, commentId);

    return this.post(endpoint, data)
      .then((response) =>
        this.useCompactWorkItemAPI && issueId ? this.normalizeCommentReaction(response?.data) : response?.data
      )
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async listIssueCommentReactions(
    workspaceSlug: string,
    projectId: string,
    commentId: string,
    issueId?: string
  ): Promise<TIssueCommentReaction[]> {
    const endpoint =
      this.useCompactWorkItemAPI && issueId
        ? `${this.compactWorkItemPath(issueId)}/comments/${commentId}/reactions`
        : this.legacyCommentReactionPath(workspaceSlug, projectId, commentId);

    return this.get(endpoint)
      .then((response) =>
        this.useCompactWorkItemAPI && issueId
          ? (response?.data?.items ?? []).map((reaction: CompactCommentReaction) =>
              this.normalizeCommentReaction(reaction)
            )
          : response?.data
      )
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async deleteIssueCommentReaction(
    workspaceSlug: string,
    projectId: string,
    commentId: string,
    reaction: string,
    issueId?: string
  ): Promise<any> {
    const endpoint =
      this.useCompactWorkItemAPI && issueId
        ? `${this.compactWorkItemPath(issueId)}/comments/${commentId}/reactions/${reaction}`
        : `${this.legacyCommentReactionPath(workspaceSlug, projectId, commentId)}${reaction}/`;

    return this.delete(endpoint)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }
}
