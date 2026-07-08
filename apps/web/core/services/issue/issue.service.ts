/**
 * Copyright (c) 2023-present Plane Software, Inc. and contributors
 * SPDX-License-Identifier: AGPL-3.0-only
 * See the LICENSE file for details.
 */

// plane imports
import { API_BASE_URL } from "@plane/constants";
import { EIssueServiceType } from "@plane/types";
import type {
  TIssueParams,
  IIssueDisplayProperties,
  TBulkOperationsPayload,
  TIssue,
  TIssueActivity,
  TIssueLink,
  TIssueServiceType,
  TIssuesResponse,
  TIssueSubIssues,
} from "@plane/types";
// services
import { APIService } from "@/services/api.service";

type TWorkspaceIdResolver = (workspaceSlug: string) => string | undefined;

type TCompactWorkItemsResponse = {
  items?: TIssue[];
  next_cursor?: string;
};

export class IssueService extends APIService {
  private serviceType: TIssueServiceType;
  private workspaceIdResolver?: TWorkspaceIdResolver;

  constructor(
    serviceType: TIssueServiceType = EIssueServiceType.ISSUES,
    workspaceIdResolver?: TWorkspaceIdResolver
  ) {
    super(API_BASE_URL);
    this.serviceType = serviceType;
    this.workspaceIdResolver = workspaceIdResolver;
  }

  private get useCompactWorkItemAPI() {
    return this.serviceType !== EIssueServiceType.EPICS;
  }

  private compactWorkItemPath(issueId: string) {
    return `/api/v2/work-items/${issueId}`;
  }

  private compactWorkItemsPath() {
    return "/api/v2/work-items";
  }

  private workspaceId(workspaceSlug: string) {
    return this.workspaceIdResolver?.(workspaceSlug) ?? workspaceSlug;
  }

  private compactWorkItemListParams(
    workspaceSlug: string,
    projectId: string,
    queries?: Partial<Record<TIssueParams, string | boolean>> | any
  ) {
    const params = { ...(queries ?? {}) };

    params.workspace_id = this.workspaceId(workspaceSlug);
    params.project_id = projectId;

    if (params.per_page && !params.limit) params.limit = params.per_page;
    if (params.order_by && !params.sort) params.sort = String(params.order_by).replace(/^-/, "");
    if (params.assignees && !params.assignee_id) params.assignee_id = params.assignees;
    if (params.labels && !params.label_id) params.label_id = params.labels;
    if (params.modules && !params.module_id) params.module_id = params.modules;
    if (params.states && !params.state_id) params.state_id = params.states;

    delete params.per_page;
    delete params.order_by;
    delete params.assignees;
    delete params.labels;
    delete params.modules;
    delete params.states;

    return params;
  }

  private compactWorkItemPayload(workspaceSlug: string, projectId: string, data: Partial<TIssue>) {
    return {
      ...data,
      workspace_id: this.workspaceId(workspaceSlug),
      project_id: projectId,
    };
  }

  private normalizeCompactWorkItemsResponse(response: TCompactWorkItemsResponse): TIssuesResponse {
    const results = response?.items ?? [];

    return {
      grouped_by: "none",
      next_cursor: response?.next_cursor ?? "",
      prev_cursor: "",
      next_page_results: !!response?.next_cursor,
      prev_page_results: false,
      total_count: results.length,
      count: results.length,
      total_pages: response?.next_cursor ? 2 : 1,
      extra_stats: null,
      results,
      total_results: results.length,
    };
  }

  private legacyIssueSubresourcePath(issueId: string, subresource: "links" | "issue-links") {
    return `${this.serviceType}/${issueId}/${this.serviceType === EIssueServiceType.EPICS ? "links" : subresource}/`;
  }

  async createIssue(workspaceSlug: string, projectId: string, data: Partial<TIssue>): Promise<TIssue> {
    const endpoint = this.useCompactWorkItemAPI
      ? this.compactWorkItemsPath()
      : `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/`;
    const payload = this.useCompactWorkItemAPI ? this.compactWorkItemPayload(workspaceSlug, projectId, data) : data;

    return this.post(endpoint, payload)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async getIssuesFromServer(
    workspaceSlug: string,
    projectId: string,
    queries?: any,
    config = {}
  ): Promise<TIssuesResponse> {
    if (this.useCompactWorkItemAPI) {
      return this.get(
        this.compactWorkItemsPath(),
        {
          params: this.compactWorkItemListParams(workspaceSlug, projectId, queries),
        },
        config
      )
        .then((response) => this.normalizeCompactWorkItemsResponse(response?.data))
        .catch((error) => {
          throw error?.response?.data;
        });
    }

    const path =
      (queries?.expand as string)?.includes("issue_relation") && !queries.group_by
        ? `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}-detail/`
        : `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/`;
    return this.get(
      path,
      {
        params: queries,
      },
      config
    )
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async getIssuesForSync(
    workspaceSlug: string,
    projectId: string,
    queries?: any,
    config = {}
  ): Promise<TIssuesResponse> {
    if (this.useCompactWorkItemAPI) {
      return this.getIssuesFromServer(workspaceSlug, projectId, queries, config);
    }

    return this.get(
      `/api/workspaces/${workspaceSlug}/projects/${projectId}/v2/${this.serviceType}/`,
      { params: queries },
      config
    )
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async getIssues(
    workspaceSlug: string,
    projectId: string,
    queries?: Partial<Record<TIssueParams, string | boolean>>,
    config = {}
  ): Promise<TIssuesResponse> {
    return this.getIssuesFromServer(workspaceSlug, projectId, queries, config);
  }

  async getDeletedIssues(workspaceSlug: string, projectId: string, queries?: any): Promise<TIssuesResponse> {
    return this.get(`/api/workspaces/${workspaceSlug}/projects/${projectId}/deleted-issues/`, {
      params: queries,
    })
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async getIssuesWithParams(
    workspaceSlug: string,
    projectId: string,
    queries?: any
  ): Promise<TIssue[] | { [key: string]: TIssue[] }> {
    if (this.useCompactWorkItemAPI) {
      return this.get(this.compactWorkItemsPath(), {
        params: this.compactWorkItemListParams(workspaceSlug, projectId, queries),
      })
        .then((response) => response?.data?.items ?? [])
        .catch((error) => {
          throw error?.response?.data;
        });
    }

    return this.get(`/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/`, {
      params: queries,
    })
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async retrieve(workspaceSlug: string, projectId: string, issueId: string, queries?: any): Promise<TIssue> {
    const endpoint = this.useCompactWorkItemAPI
      ? this.compactWorkItemPath(issueId)
      : `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/`;

    return this.get(endpoint, {
      params: queries,
    })
      .then(async (response) => {
        // add is_epic flag when the service type is epic
        if (response.data && this.serviceType === EIssueServiceType.EPICS) {
          response.data.is_epic = true;
        }
        return response?.data;
      })
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async retrieveIssues(workspaceSlug: string, projectId: string, issueIds: string[]): Promise<TIssue[]> {
    return this.get(`/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/list/`, {
      params: { issues: issueIds.join(",") },
    })
      .then(async (response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async getIssueActivities(workspaceSlug: string, projectId: string, issueId: string): Promise<TIssueActivity[]> {
    return this.get(`/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/history/`)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async addIssueToCycle(
    workspaceSlug: string,
    projectId: string,
    cycleId: string,
    data: {
      issues: string[];
    }
  ) {
    return this.post(`/api/workspaces/${workspaceSlug}/projects/${projectId}/cycles/${cycleId}/cycle-issues/`, data)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async removeIssueFromCycle(workspaceSlug: string, projectId: string, cycleId: string, bridgeId: string) {
    return this.delete(
      `/api/workspaces/${workspaceSlug}/projects/${projectId}/cycles/${cycleId}/cycle-issues/${bridgeId}/`
    )
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async createIssueRelation(
    workspaceSlug: string,
    projectId: string,
    issueId: string,
    data: {
      related_list: Array<{
        relation_type: "duplicate" | "relates_to" | "blocked_by";
        related_issue: string;
      }>;
      relation?: "blocking" | null;
    }
  ) {
    return this.post(
      `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/issue-relation/`,
      data
    )
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response;
      });
  }

  async deleteIssueRelation(workspaceSlug: string, projectId: string, issueId: string, relationId: string) {
    return this.delete(
      `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/issue-relation/${relationId}/`
    )
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response;
      });
  }

  async getIssueDisplayProperties(workspaceSlug: string, projectId: string): Promise<any> {
    return this.get(`/api/workspaces/${workspaceSlug}/projects/${projectId}/issue-display-properties/`)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async updateIssueDisplayProperties(
    workspaceSlug: string,
    projectId: string,
    data: IIssueDisplayProperties
  ): Promise<any> {
    return this.post(`/api/workspaces/${workspaceSlug}/projects/${projectId}/issue-display-properties/`, {
      properties: data,
    })
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async patchIssue(workspaceSlug: string, projectId: string, issueId: string, data: Partial<TIssue>): Promise<any> {
    const endpoint = this.useCompactWorkItemAPI
      ? this.compactWorkItemPath(issueId)
      : `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/`;

    return this.patch(endpoint, data)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async deleteIssue(workspaceSlug: string, projectId: string, issuesId: string): Promise<any> {
    const endpoint = this.useCompactWorkItemAPI
      ? this.compactWorkItemPath(issuesId)
      : `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issuesId}/`;

    return this.delete(endpoint)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async updateIssueDates(
    workspaceSlug: string,
    projectId: string,
    updates: { id: string; start_date?: string; target_date?: string }[]
  ): Promise<void> {
    return this.post(`/api/workspaces/${workspaceSlug}/projects/${projectId}/issue-dates/`, { updates })
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async subIssues(
    workspaceSlug: string,
    projectId: string,
    issueId: string,
    queries?: Partial<Record<TIssueParams, string | boolean>>
  ): Promise<TIssueSubIssues> {
    return this.get(
      `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/${this.serviceType === EIssueServiceType.EPICS ? "issues" : "sub-issues"}/`,
      { params: queries }
    )
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async addSubIssues(
    workspaceSlug: string,
    projectId: string,
    issueId: string,
    data: { sub_issue_ids: string[] }
  ): Promise<TIssueSubIssues> {
    return this.post(
      `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/${this.serviceType === EIssueServiceType.EPICS ? "issues" : "sub-issues"}/`,
      data
    )
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async fetchIssueLinks(workspaceSlug: string, projectId: string, issueId: string): Promise<TIssueLink[]> {
    const endpoint = this.useCompactWorkItemAPI
      ? `${this.compactWorkItemPath(issueId)}/links`
      : `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.legacyIssueSubresourcePath(issueId, "issue-links")}`;

    return this.get(endpoint)
      .then((response) => (this.useCompactWorkItemAPI ? response?.data?.items : response?.data))
      .catch((error) => {
        throw error?.response;
      });
  }

  async createIssueLink(
    workspaceSlug: string,
    projectId: string,
    issueId: string,
    data: Partial<TIssueLink>
  ): Promise<TIssueLink> {
    const endpoint = this.useCompactWorkItemAPI
      ? `${this.compactWorkItemPath(issueId)}/links`
      : `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.legacyIssueSubresourcePath(issueId, "issue-links")}`;

    return this.post(endpoint, data)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response;
      });
  }

  async updateIssueLink(
    workspaceSlug: string,
    projectId: string,
    issueId: string,
    linkId: string,
    data: Partial<TIssueLink>
  ): Promise<TIssueLink> {
    const endpoint = this.useCompactWorkItemAPI
      ? `${this.compactWorkItemPath(issueId)}/links/${linkId}`
      : `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.legacyIssueSubresourcePath(issueId, "issue-links")}${linkId}/`;

    return this.patch(endpoint, data)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response;
      });
  }

  async deleteIssueLink(workspaceSlug: string, projectId: string, issueId: string, linkId: string): Promise<any> {
    const endpoint = this.useCompactWorkItemAPI
      ? `${this.compactWorkItemPath(issueId)}/links/${linkId}`
      : `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.legacyIssueSubresourcePath(issueId, "issue-links")}${linkId}/`;

    return this.delete(endpoint)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async bulkOperations(workspaceSlug: string, projectId: string, data: TBulkOperationsPayload): Promise<any> {
    return this.post(`/api/workspaces/${workspaceSlug}/projects/${projectId}/bulk-operation-issues/`, data)
      .then(async (response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async bulkDeleteIssues(
    workspaceSlug: string,
    projectId: string,
    data: {
      issue_ids: string[];
    }
  ): Promise<any> {
    return this.delete(`/api/workspaces/${workspaceSlug}/projects/${projectId}/bulk-delete-issues/`, data)
      .then(async (response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async bulkArchiveIssues(
    workspaceSlug: string,
    projectId: string,
    data: {
      issue_ids: string[];
    }
  ): Promise<{
    archived_at: string;
  }> {
    return this.post(`/api/workspaces/${workspaceSlug}/projects/${projectId}/bulk-archive-issues/`, data)
      .then(async (response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  // issue subscriptions
  async getIssueNotificationSubscriptionStatus(
    workspaceSlug: string,
    projectId: string,
    issueId: string
  ): Promise<{
    subscribed: boolean;
  }> {
    return this.get(`/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/subscribe/`)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async unsubscribeFromIssueNotifications(workspaceSlug: string, projectId: string, issueId: string): Promise<any> {
    return this.delete(
      `/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/subscribe/`
    )
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async subscribeToIssueNotifications(workspaceSlug: string, projectId: string, issueId: string): Promise<any> {
    return this.post(`/api/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/subscribe/`)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async bulkSubscribeIssues(
    workspaceSlug: string,
    projectId: string,
    data: {
      issue_ids: string[];
    }
  ): Promise<any> {
    return this.post(`/api/workspaces/${workspaceSlug}/projects/${projectId}/bulk-subscribe-issues/`, data)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async getIssueMetaFromURL(
    workspaceSlug: string,
    projectId: string,
    issueId: string
  ): Promise<{
    project_identifier: string;
    sequence_id: string;
  }> {
    return this.get(`/api/workspaces/${workspaceSlug}/projects/${projectId}/issues/${issueId}/meta/`)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async retrieveWithIdentifier(
    workspaceSlug: string,
    project_identifier: string,
    issue_sequence: string,
    queries?: any
  ): Promise<TIssue> {
    return this.get(`/api/workspaces/${workspaceSlug}/work-items/${project_identifier}-${issue_sequence}/`, {
      params: queries,
    })
      .then(async (response) => {
        // add is_epic flag when the service type is epic
        if (response.data && this.serviceType === EIssueServiceType.EPICS) {
          response.data.is_epic = true;
        }
        return response?.data;
      })
      .catch((error) => {
        throw error?.response?.data;
      });
  }
}
