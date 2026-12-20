'use client';

import * as React from 'react';
import { Button } from '../button';
import { Dialog } from '../dialog';
import { Input } from '../input';
import { createEditorRoute } from './route';

export const PanelEditor = createEditorRoute({ React, Button, Modal: Dialog, Input }) as React.ComponentType<{
  tag: string;
  hasChanges?: boolean;
  children?: React.ReactNode;
  project: string;
}>;
