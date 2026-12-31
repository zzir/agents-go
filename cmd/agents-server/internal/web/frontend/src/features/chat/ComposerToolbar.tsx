import type { ReactNode } from 'react';
import { ActionList, ActionMenu, ButtonGroup, IconButton } from '@primer/react';
import { ClockIcon, ImageIcon, PaperAirplaneIcon, PlusIcon, SquareCircleIcon, TriangleDownIcon } from '@primer/octicons-react';

export const QUEUE_PROMPT = 'Queue after this step';

interface ComposerToolbarProps {
  image: { enabled: boolean; hint: string };
  plusItems?: ReactNode;
  children?: ReactNode;
  onImage: () => void;
  running: boolean;
  slack: boolean;
  sendDisabled: boolean;
  onCancel: (graceful: boolean) => void;
  onFollowUp?: () => void;
}

export function ComposerToolbar({
  image, plusItems, children, onImage, running, slack, sendDisabled, onCancel, onFollowUp,
}: ComposerToolbarProps) {
  const variant = sendDisabled ? 'default' : 'primary';
  const menu = running && (
    <ActionMenu>
      <ActionMenu.Anchor>
        <IconButton type="button" icon={TriangleDownIcon} variant={onFollowUp ? variant : 'invisible'}
          aria-label="More actions for this run" className="composer-run-menu" />
      </ActionMenu.Anchor>
      <ActionMenu.Overlay side="outside-top" align="end" width={slack ? 'medium' : 'small'}>
        <ActionList>
          {onFollowUp ? (
            <>
              <ActionList.Item disabled={sendDisabled} onSelect={onFollowUp}>
                <ActionList.LeadingVisual><ClockIcon /></ActionList.LeadingVisual>
                Send after run
              </ActionList.Item>
              <ActionList.Divider />
            </>
          ) : (
            <ActionList.Item variant="danger" onSelect={() => onCancel(false)}>
              <ActionList.LeadingVisual><SquareCircleIcon /></ActionList.LeadingVisual>
              {slack ? 'Stop run and Slack relays' : 'Stop now'}
            </ActionList.Item>
          )}
          <ActionList.Item onSelect={() => onCancel(true)}>
            <ActionList.LeadingVisual><SquareCircleIcon /></ActionList.LeadingVisual>
            Stop after turn
          </ActionList.Item>
        </ActionList>
      </ActionMenu.Overlay>
    </ActionMenu>
  );
  return (
    <>
      <div className="chat-input-toolbar">
        {(image.enabled || plusItems != null) && (
          <ActionMenu>
            <ActionMenu.Anchor>
              <IconButton type="button" icon={PlusIcon} variant="invisible" aria-label="Add" />
            </ActionMenu.Anchor>
            <ActionMenu.Overlay>
              <ActionList>
                <ActionList.Item disabled={!image.enabled || !!onFollowUp} onSelect={onImage}>
                  <ActionList.LeadingVisual><ImageIcon /></ActionList.LeadingVisual>
                  Image…
                  {onFollowUp
                    ? <ActionList.Description variant="block">Images go with a new message.</ActionList.Description>
                    : image.hint && <ActionList.Description variant="block">{image.hint}</ActionList.Description>}
                </ActionList.Item>
                {plusItems}
              </ActionList>
            </ActionMenu.Overlay>
          </ActionMenu>
        )}
        {children}
      </div>
      <div className="chat-input-toolbar-send">
        {running && (
          <IconButton type="button" icon={SquareCircleIcon} variant="invisible" className="composer-stop"
            aria-label={slack ? 'Stop this run and its Slack relays' : 'Stop now'}
            onClick={e => onCancel(e.shiftKey)} />
        )}
        {onFollowUp ? (
          <ButtonGroup role="group" aria-label="Run actions">
            <IconButton type="submit" icon={PaperAirplaneIcon} variant={variant} aria-label={QUEUE_PROMPT} disabled={sendDisabled} />
            {menu}
          </ButtonGroup>
        ) : running ? menu : (
          <IconButton type="submit" icon={PaperAirplaneIcon} variant={sendDisabled ? 'invisible' : 'primary'}
            aria-label="Send" disabled={sendDisabled} />
        )}
      </div>
    </>
  );
}
