import { SfngTabComponent } from './tab';

describe('SfngTabComponent', () => {
  it('emits when its title changes so the tab group can refresh its header', () => {
    const tab = new SfngTabComponent();
    const titleChange = jasmine.createSpy('titleChange');
    tab.titleChange.subscribe(titleChange);

    tab.title = 'Connections';
    tab.title = 'الاتصالات';
    tab.title = 'الاتصالات';

    expect(titleChange).toHaveBeenCalledTimes(2);
    expect(tab.title).toBe('الاتصالات');
  });
});
