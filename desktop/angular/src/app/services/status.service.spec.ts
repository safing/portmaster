import { TestBed } from '@angular/core/testing';
import { PortapiService } from '@safing/portmaster-api';
import { NEVER } from 'rxjs';

import { StatusService } from './status.service';

describe('StatusService', () => {
  let service: StatusService;

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [
        { provide: PortapiService, useValue: { qsub: jasmine.createSpy().and.returnValue(NEVER) } },
      ],
    });
    service = TestBed.inject(StatusService);
  });

  it('should be created', () => {
    expect(service).toBeTruthy();
  });
});
