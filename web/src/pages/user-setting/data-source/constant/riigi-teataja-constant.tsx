/*
 *  Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *      http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 */

import { FormFieldType } from '@/components/dynamic-form';
import { TFunction } from 'i18next';

export const riigiTeatajaConstant = (t: TFunction) => [
  {
    label: t('setting.dataSourceFieldRiigiTeatajaDocumentTypes'),
    name: 'config.document_types',
    type: FormFieldType.MultiSelect,
    required: true,
    options: [
      { label: t('setting.riigiTeatajaLaw'), value: 'law' },
      { label: t('setting.riigiTeatajaRegulation'), value: 'regulation' },
      { label: t('setting.riigiTeatajaOrder'), value: 'order' },
      {
        label: t('setting.riigiTeatajaRiigikoguDecision'),
        value: 'riigikogu_decision',
      },
    ],
    tooltip: t('setting.riigiTeatajaDocumentTypesTip'),
  },
  {
    label: t('setting.dataSourceFieldRiigiTeatajaLawsWithAbbreviation'),
    name: 'config.laws_with_abbreviation',
    type: FormFieldType.Checkbox,
    required: false,
    tooltip: t('setting.riigiTeatajaLawsWithAbbreviationTip'),
  },
  {
    label: t('setting.dataSourceFieldRiigiTeatajaActs'),
    name: 'config.acts',
    type: FormFieldType.Tag,
    required: false,
    tooltip: t('setting.riigiTeatajaActsTip'),
  },
  {
    label: t('setting.dataSourceFieldRiigiTeatajaUpcoming'),
    name: 'config.upcoming',
    type: FormFieldType.Select,
    required: true,
    options: [
      { label: t('setting.riigiTeatajaUpcomingChanges'), value: 'changes' },
      { label: t('setting.riigiTeatajaUpcomingFull'), value: 'full' },
      { label: t('setting.riigiTeatajaUpcomingNone'), value: 'none' },
    ],
    tooltip: t('setting.riigiTeatajaUpcomingTip'),
  },
];
