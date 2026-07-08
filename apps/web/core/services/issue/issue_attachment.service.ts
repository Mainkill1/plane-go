/**
 * Copyright (c) 2023-present Plane Software, Inc. and contributors
 * SPDX-License-Identifier: AGPL-3.0-only
 * See the LICENSE file for details.
 */

import type { AxiosRequestConfig } from "axios";
import { API_BASE_URL } from "@plane/constants";
// plane types
import { getFileMetaDataForUpload, generateFileUploadPayload } from "@plane/services";
import type { TIssueAttachment, TIssueAttachmentUploadResponse, TIssueServiceType } from "@plane/types";
import { EIssueServiceType } from "@plane/types";
// services
import { APIService } from "@/services/api.service";
import { FileUploadService } from "@/services/file-upload.service";

export class IssueAttachmentService extends APIService {
  private fileUploadService: FileUploadService;
  private serviceType: TIssueServiceType;

  constructor(serviceType: TIssueServiceType = EIssueServiceType.ISSUES) {
    super(API_BASE_URL);
    // upload service
    this.fileUploadService = new FileUploadService();
    this.serviceType = serviceType;
  }

  private get useCompactWorkItemAPI() {
    return this.serviceType !== EIssueServiceType.EPICS;
  }

  private legacyAttachmentBasePath(workspaceSlug: string, projectId: string, issueId: string) {
    return `/api/assets/v2/workspaces/${workspaceSlug}/projects/${projectId}/${this.serviceType}/${issueId}/attachments/`;
  }

  private compactAttachmentBasePath(issueId: string) {
    return `/api/v2/work-items/${issueId}/attachments`;
  }

  private async updateIssueAttachmentUploadStatus(
    workspaceSlug: string,
    projectId: string,
    issueId: string,
    attachmentId: string
  ): Promise<void> {
    const endpoint = this.useCompactWorkItemAPI
      ? `${this.compactAttachmentBasePath(issueId)}/${attachmentId}`
      : `${this.legacyAttachmentBasePath(workspaceSlug, projectId, issueId)}${attachmentId}/`;

    return this.patch(endpoint)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async uploadIssueAttachment(
    workspaceSlug: string,
    projectId: string,
    issueId: string,
    file: File,
    uploadProgressHandler?: AxiosRequestConfig["onUploadProgress"]
  ): Promise<TIssueAttachment> {
    const fileMetaData = await getFileMetaDataForUpload(file);
    const endpoint = this.useCompactWorkItemAPI
      ? this.compactAttachmentBasePath(issueId)
      : this.legacyAttachmentBasePath(workspaceSlug, projectId, issueId);

    return this.post(endpoint, fileMetaData)
      .then(async (response) => {
        const signedURLResponse: TIssueAttachmentUploadResponse = response?.data;
        const fileUploadPayload = generateFileUploadPayload(signedURLResponse, file);
        await this.fileUploadService.uploadFile(
          signedURLResponse.upload_data.url,
          fileUploadPayload,
          uploadProgressHandler
        );
        await this.updateIssueAttachmentUploadStatus(workspaceSlug, projectId, issueId, signedURLResponse.asset_id);
        return signedURLResponse.attachment;
      })
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async getIssueAttachments(workspaceSlug: string, projectId: string, issueId: string): Promise<TIssueAttachment[]> {
    const endpoint = this.useCompactWorkItemAPI
      ? this.compactAttachmentBasePath(issueId)
      : this.legacyAttachmentBasePath(workspaceSlug, projectId, issueId);

    return this.get(endpoint)
      .then((response) => (this.useCompactWorkItemAPI ? response?.data?.items : response?.data))
      .catch((error) => {
        throw error?.response?.data;
      });
  }

  async deleteIssueAttachment(
    workspaceSlug: string,
    projectId: string,
    issueId: string,
    assetId: string
  ): Promise<TIssueAttachment> {
    const endpoint = this.useCompactWorkItemAPI
      ? `${this.compactAttachmentBasePath(issueId)}/${assetId}`
      : `${this.legacyAttachmentBasePath(workspaceSlug, projectId, issueId)}${assetId}/`;

    return this.delete(endpoint)
      .then((response) => response?.data)
      .catch((error) => {
        throw error?.response?.data;
      });
  }
}
