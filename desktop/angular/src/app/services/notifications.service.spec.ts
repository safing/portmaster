import { HttpClient } from '@angular/common/http';
import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { PortapiService } from '@safing/portmaster-api';
import { DataReply } from '@safing/portmaster-api';
import { firstValueFrom, of, PartialObserver, Subject } from 'rxjs';
import { INTEGRATION_SERVICE } from '../integration';
import { ActionIndicatorService } from '../shared/action-indicator';
import { Action, Notification, NotificationState, NotificationType } from './notifications.types';
import { NotificationsService } from './notifications.service';

describe('NotificationsService', () => {
  let service: NotificationsService;
  let queryResults: Subject<DataReply<Notification>>;
  let watchedNotifications: Subject<Notification[]>;
  let portapi: jasmine.SpyObj<PortapiService>;
  let actionIndicator: jasmine.SpyObj<ActionIndicatorService>;

  beforeEach(() => {
    queryResults = new Subject<DataReply<Notification>>();
    watchedNotifications = new Subject<Notification[]>();
    portapi = jasmine.createSpyObj<PortapiService>('PortapiService', ['query', 'watchAll', 'update', 'create']);
    portapi.query.and.returnValue(queryResults.asObservable());
    portapi.watchAll.and.returnValue(watchedNotifications.asObservable());
    portapi.update.and.returnValue(of(undefined));
    portapi.create.and.returnValue(of(undefined));
    actionIndicator = jasmine.createSpyObj<ActionIndicatorService>('ActionIndicatorService', ['error', 'getErrorMessgae', 'httpObserver']);
    actionIndicator.getErrorMessgae.and.returnValue('test error');
    actionIndicator.httpObserver.and.returnValue({ next: () => undefined, error: () => undefined });

    TestBed.configureTestingModule({
      providers: [
        NotificationsService,
        { provide: PortapiService, useValue: portapi },
        { provide: Router, useValue: jasmine.createSpyObj<Router>('Router', ['navigate']) },
        { provide: HttpClient, useValue: jasmine.createSpyObj<HttpClient>('HttpClient', ['request']) },
        { provide: ActionIndicatorService, useValue: actionIndicator },
        {
          provide: INTEGRATION_SERVICE,
          useValue: { openExternal: jasmine.createSpy('openExternal').and.resolveTo(undefined) },
        },
      ],
    });

    service = TestBed.inject(NotificationsService);
  });

  afterEach(() => {
    queryResults.complete();
    watchedNotifications.complete();
    TestBed.resetTestingModule();
  });

  it('should be created', () => {
    expect(service).toBeTruthy();
  });

  it('should collect queried notifications into an array', () => {
    const observer = createSpyObserver();
    service.query('updates:').subscribe(observer);

    expect(portapi.query).toHaveBeenCalledWith('notifications:all/updates:');

    const first = createNotification({ EventID: 'updates:core-update-available', Message: 'Update available' });
    const second = createNotification({ EventID: 'updates:ui-reload-required', Message: 'UI reload required' });
    queryResults.next(createDataReply(first, 'notifications:all/updates:core-update-available'));
    queryResults.next(createDataReply(second, 'notifications:all/updates:ui-reload-required'));

    expect(observer.next).not.toHaveBeenCalled();
    queryResults.complete();

    expect(observer.next).toHaveBeenCalledWith([first, second]);
    expect(observer.error).not.toHaveBeenCalled();
    expect(observer.complete).toHaveBeenCalled();
  });

  describe('execute notification actions', () => {
    it('should execute a generic action and update the notification by EventID', async () => {
      const notification = createNotification({ EventID: 'updates:core-update-available' });
      const action: Action = { ID: 'restart', Text: 'Restart', Visibility: '', Type: '' };

      await firstValueFrom(service.execute(notification, action));

      expect(portapi.update).toHaveBeenCalledWith(
        'notifications:all/updates:core-update-available',
        { EventID: 'updates:core-update-available', SelectedActionID: 'restart' },
      );
    });

    it('should execute an action using a notification key', async () => {
      const action: Action = { ID: 'restart', Text: 'Restart', Visibility: '', Type: '' };

      await firstValueFrom(service.execute('updates:core-update-available', action));

      expect(portapi.update).toHaveBeenCalledWith(
        'notifications:all/updates:core-update-available',
        { EventID: 'updates:core-update-available', SelectedActionID: 'restart' },
      );
    });

    it('should report a failed UI action and avoid updating the notification', async () => {
      const notification = createNotification({ EventID: 'updates:core-update-available' });
      const action: Action = {
        ID: 'restart',
        Text: 'Restart',
        Visibility: '',
        Type: 'ui',
        Payload: {},
        Run: async () => { throw new Error('action failed'); },
      };

      await firstValueFrom(service.execute(notification, action));

      expect(actionIndicator.error).toHaveBeenCalled();
      expect(portapi.update).not.toHaveBeenCalled();
    });
  });

  describe('resolving pending actions', () => {
    it('should mark a notification as responded by EventID', async () => {
      const notification = createNotification({ EventID: 'updates:core-update-available' });

      await firstValueFrom(service.resolvePending(notification, 100));

      expect(portapi.update).toHaveBeenCalledWith(
        'notifications:all/updates:core-update-available',
        { EventID: 'updates:core-update-available', State: NotificationState.Responded },
      );
    });

    it('should reject an already executed notification', () => {
      const notification = createNotification({
        EventID: 'updates:core-update-available',
        State: NotificationState.Executed,
      });
      const observer = createSpyObserver();

      service.resolvePending(notification).subscribe(observer);

      expect(observer.error).toHaveBeenCalledWith('Notification updates:core-update-available already executed');
      expect(portapi.update).not.toHaveBeenCalled();
    });

    it('should mark a notification as responded using a key', async () => {
      await firstValueFrom(service.resolvePending('updates:core-update-available', 100));

      expect(portapi.update).toHaveBeenCalledWith(
        'notifications:all/updates:core-update-available',
        { EventID: 'updates:core-update-available', State: NotificationState.Responded },
      );
    });
  });

  describe('watching notifications', () => {
    it('should emit active notifications and omit non-active notifications', () => {
      const observer = createSpyObserver();
      service.new$.subscribe(observer);

      const activeWithoutState = createNotification({ EventID: 'new-notif-1', State: undefined as any });
      const active = createNotification({ EventID: 'new-notif-2', State: NotificationState.Active });
      const invalid = createNotification({ EventID: 'new-notif-3', State: NotificationState.Invalid });
      const pending = createNotification({ EventID: 'new-notif-4', State: NotificationState.Responded });

      watchedNotifications.next([activeWithoutState, active, invalid, pending]);

      expect(observer.complete).not.toHaveBeenCalled();
      expect(observer.error).not.toHaveBeenCalled();
      expect(observer.next).toHaveBeenCalledWith([activeWithoutState, active]);
    });
  });

  describe('creating notifications', () => {
    it('should create a notification object', async () => {
      const notification: Partial<Notification> = {
        EventID: 'my-awesome-notification',
        AvailableActions: [
          { ID: 'action-no', Text: 'No', Visibility: '', Type: '' },
          { ID: 'force-no', Text: 'Hell No', Visibility: '', Type: '' },
        ],
        Message: 'Update complete, do you want to reboot?',
        Type: NotificationType.Warning,
      };

      await firstValueFrom(service.create(notification));

      expect(portapi.create).toHaveBeenCalledWith(
        'notifications:all/my-awesome-notification',
        notification,
      );
    });

    it('should create a notification using parameters', async () => {
      await firstValueFrom(service.create('my-param-notification', 'message', NotificationType.Prompt, {
        Title: 'Prompt title',
        Expires: 100,
      }));

      expect(portapi.create).toHaveBeenCalledWith(
        'notifications:all/my-param-notification',
        {
          Title: 'Prompt title',
          Expires: 100,
          EventID: 'my-param-notification',
          State: NotificationState.Active,
          Message: 'message',
          Type: NotificationType.Prompt,
        },
      );
    });
  });
});

function createNotification(overrides: Partial<Notification> = {}): Notification {
  return {
    EventID: 'test:notification',
    GUID: 'test-guid',
    Type: NotificationType.Info,
    Message: 'Test notification',
    Title: 'Test',
    Category: '',
    EventData: null,
    Expires: 0,
    State: NotificationState.Active,
    AvailableActions: [],
    SelectedActionID: '',
    ...overrides,
  };
}

function createDataReply(data: Notification, key: string): DataReply<Notification> {
  return { id: 'test-request', type: 'ok', key, data };
}

function createSpyObserver(): PartialObserver<any> {
  return jasmine.createSpyObj('observer', ['next', 'error', 'complete']);
}
