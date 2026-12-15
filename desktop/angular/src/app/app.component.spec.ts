import { Overlay } from '@angular/cdk/overlay';
import { TestBed, waitForAsync } from '@angular/core/testing';
import { RouterTestingModule } from '@angular/router/testing';
import { PortapiService } from '@safing/portmaster-api';
import { OverlayStepper, SfngDialogService } from '@safing/ui';
import { of } from 'rxjs';
import { AppComponent } from './app.component';
import { INTEGRATION_SERVICE } from './integration';
import { UIStateService } from './services';
import { ExitService } from './shared/exit-screen';

describe('AppComponent', () => {
  beforeEach(waitForAsync(() => {
    TestBed.configureTestingModule({
      imports: [
        RouterTestingModule
      ],
      declarations: [
        AppComponent
      ],
      providers: [
        { provide: PortapiService, useValue: { connected$: of(false) } },
        { provide: ExitService, useValue: { showOverlay$: of(false) } },
        { provide: OverlayStepper, useValue: {} },
        { provide: SfngDialogService, useValue: {} },
        { provide: Overlay, useValue: {} },
        { provide: UIStateService, useValue: {} },
        { provide: INTEGRATION_SERVICE, useValue: {} },
      ],
    }).compileComponents();
  }));

  it('should create the app', () => {
    const fixture = TestBed.createComponent(AppComponent);
    const app = fixture.componentInstance;
    expect(app).toBeTruthy();
  });

  it(`should have as title 'portmaster'`, () => {
    const fixture = TestBed.createComponent(AppComponent);
    const app = fixture.componentInstance;
    expect(app.title).toEqual('portmaster');
  });
});
