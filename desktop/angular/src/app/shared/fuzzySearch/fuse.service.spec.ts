import { FuzzySearchService } from './fuse.service';

describe('FuzzySearchService', () => {
  let service: FuzzySearchService;

  beforeEach(() => {
    service = new FuzzySearchService();
  });

  it('does not deep-clone items when searchTerm is empty', () => {
    const profileA = { Name: 'Firefox', PresentationPath: '/usr/bin/firefox', Config: { a: 1 } };
    const profileB = { Name: 'Chromium', PresentationPath: '/usr/bin/chromium', Config: { b: 2 } };
    const list = [profileA, profileB];

    const result = service.searchList(list, '', {
      keys: ['Name', 'PresentationPath'],
      minMatchCharLength: 3,
    });

    expect(result.length).toBe(2);
    expect(result[0].item).toBe(profileA);
    expect(result[1].item).toBe(profileB);
  });

  it('clones matched items before highlighting so originals are not mutated', () => {
    const profile = { Name: 'Firefox Browser', PresentationPath: '/usr/bin/firefox' };
    const result = service.searchList([profile], 'Firefox', {
      ignoreLocation: true,
      ignoreFieldNorm: true,
      threshold: 0.1,
      minMatchCharLength: 3,
      keys: ['Name', 'PresentationPath'],
    });

    expect(result.length).toBe(1);
    expect(result[0].item).not.toBe(profile);
    expect(result[0].item.Name).toContain('<em class="search-result">');
    expect(profile.Name).toBe('Firefox Browser');
  });
});
